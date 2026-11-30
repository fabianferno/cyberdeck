package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

// stdin is replaced by tests.
var stdin io.Reader = os.Stdin

// palette mirrors docs/UI.md for drawing on a desktop terminal.
var palette = [16][3]uint8{
	{0x07, 0x0A, 0x09}, {0xCF, 0xEF, 0xDF}, {0x8F, 0xA8, 0x9B}, {0x6F, 0x8F, 0x7F},
	{0x7C, 0xFF, 0xB2}, {0xFF, 0xB5, 0x47}, {0xFF, 0x7A, 0x7A}, {0x0F, 0x1D, 0x17},
	{0x1F, 0x18, 0x08}, {0x1E, 0x2C, 0x26}, {0x6C, 0xA8, 0xFF}, {0x3D, 0xDC, 0x97},
	{0xF4, 0x8F, 0xD8}, {0x07, 0x0A, 0x09}, {0xFF, 0xE2, 0xB0}, {0xB7, 0x9A, 0x66},
}

// termView is deckcli's copy of the PSP's grid state (psp/src/screen.c).
type termView struct {
	mu         sync.Mutex
	cols, rows int
	cells      []proto.Cell
	seq        uint16
	have       bool
	cursor     proto.Cursor
	lastDelta  int
	frames     int
	resyncs    int
	bytes      int
	started    time.Time
	lastFrame  time.Time
}

// apply handles one hub message and returns the seq to ACK, if any.
func (v *termView) apply(p proto.Payload, frameBytes int) (ack uint16, send bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch m := p.(type) {
	case proto.ScreenFull:
		v.cols, v.rows = int(m.Cols), int(m.Rows)
		v.cells = append(v.cells[:0], m.Cells...)
		v.seq, v.have = m.Seq, true
		v.lastDelta = len(m.Cells)
	case proto.ScreenDiff:
		if !v.have || m.BaseSeq != v.seq {
			v.resyncs++
			return v.seq, true // ACK what we hold: the hub sends SCREEN_FULL
		}
		before := append([]proto.Cell(nil), v.cells...)
		if err := proto.ApplyRuns(v.cells, v.cols, v.rows, m.Runs); err != nil {
			return v.seq, true
		}
		v.lastDelta = 0
		for i := range before {
			if before[i] != v.cells[i] {
				v.lastDelta++
			}
		}
		v.seq = m.Seq
	case proto.Cursor:
		v.cursor = m
		return 0, false
	default:
		return 0, false
	}
	v.frames++
	v.bytes += frameBytes
	v.lastFrame = time.Now()
	return v.seq, true
}

func (v *termView) text() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var b strings.Builder
	for r := 0; r < v.rows; r++ {
		line := make([]rune, v.cols)
		for c := 0; c < v.cols; c++ {
			line[c] = proto.AtlasRune(v.cells[r*v.cols+c].Ch)
		}
		b.WriteString(strings.TrimRight(string(line), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// draw paints the grid with the deck palette plus a status line.
func (v *termView) draw(w io.Writer) {
	v.mu.Lock()
	defer v.mu.Unlock()
	var b strings.Builder
	b.WriteString("\x1b[H")
	for r := 0; r < v.rows; r++ {
		var prev uint8 = 0xFF
		for c := 0; c < v.cols; c++ {
			cell := v.cells[r*v.cols+c]
			attr := cell.Attr
			if v.cursor.Visible && int(v.cursor.Row) == r && int(v.cursor.Col) == c {
				attr = proto.Attr(13, 4, false) // ink on accent, as the PSP draws it
			}
			if attr != prev {
				fg, bg := palette[attr&0x0F], palette[attr>>4&0x07]
				bold := 22
				if attr&0x80 != 0 {
					bold = 1
				}
				fmt.Fprintf(&b, "\x1b[%d;38;2;%d;%d;%d;48;2;%d;%d;%dm", bold, fg[0], fg[1], fg[2], bg[0], bg[1], bg[2])
				prev = attr
			}
			b.WriteRune(proto.AtlasRune(cell.Ch))
		}
		b.WriteString("\x1b[0m\r\n")
	}
	secs := time.Since(v.started).Seconds()
	fmt.Fprintf(&b, "\x1b[0;2m%dx%d  Δ%-5d frames %-6d resyncs %d  %.1f KB/s avg  (Ctrl-] quits)\x1b[0m\x1b[K",
		v.cols, v.rows, v.lastDelta, v.frames, v.resyncs, float64(v.bytes)/1024/max(secs, 0.001))
	io.WriteString(w, b.String())
}

// term opens a TERM channel. Interactive: raw keys, the grid redrawn on
// every frame. With lineMode: stdin lines become INPUT_LINE, and the final
// screen is printed once the input ends and the screen has settled.
func (l *link) term(ctx context.Context, lineMode bool, settle time.Duration) error {
	const ch = 1
	v := &termView{started: time.Now()}
	interactive := !lineMode
	var restore func()
	if interactive {
		f, ok := stdin.(*os.File)
		if !ok || !term.IsTerminal(int(f.Fd())) {
			return errors.New("term: stdin is not a terminal (use -line for scripted input)")
		}
		old, err := term.MakeRaw(int(f.Fd()))
		if err != nil {
			return err
		}
		io.WriteString(l.out, "\x1b[?1049h\x1b[?25l\x1b[2J")
		restore = func() {
			io.WriteString(l.out, "\x1b[0m\x1b[?25h\x1b[?1049l")
			term.Restore(int(f.Fd()), old)
		}
		defer restore()
	}
	if err := l.send(ch, proto.Open{Kind: proto.KindTerm}); err != nil {
		return err
	}
	l.timeout = 0 // frames only arrive when the screen changes

	errc := make(chan error, 2)
	inputDone := make(chan struct{})
	go func() {
		var err error
		if interactive {
			err = l.rawInput(ch)
		} else {
			err = l.lineInput(ch)
		}
		close(inputDone)
		if err != nil {
			errc <- err
		}
	}()
	go func() {
		for {
			ch2, p, size, err := l.nextSized()
			if err != nil {
				errc <- err
				return
			}
			if ch2 != ch {
				continue
			}
			if n, ok := p.(proto.Notify); ok {
				errc <- fmt.Errorf("hub: %s", n.Text)
				return
			}
			if seq, ok := v.apply(p, size); ok {
				if err := l.send(ch, proto.Ack{Seq: seq}); err != nil {
					errc <- err
					return
				}
				if interactive {
					v.draw(l.out)
				}
			}
		}
	}()

	if interactive {
		select {
		case err := <-errc:
			if errors.Is(err, errQuit) {
				return nil
			}
			return err
		case <-ctx.Done():
			return nil
		}
	}
	// Line mode: after the input ends, wait until no frame has arrived for
	// `settle`, then print the screen.
	select {
	case <-inputDone:
	case err := <-errc:
		return err
	}
	for {
		v.mu.Lock()
		quiet := !v.lastFrame.IsZero() && time.Since(v.lastFrame) > settle
		v.mu.Unlock()
		if quiet {
			break
		}
		select {
		case err := <-errc:
			if !strings.HasPrefix(err.Error(), "hub: shell exited") {
				return err
			}
			// The shell ended (e.g. "exit"): print what it left on screen.
			time.Sleep(50 * time.Millisecond)
			io.WriteString(l.out, v.text())
			return nil
		case <-time.After(settle / 4):
		}
	}
	io.WriteString(l.out, v.text())
	return l.send(ch, proto.Close{})
}

var errQuit = errors.New("quit")

func (l *link) lineInput(ch uint8) error {
	sc := bufio.NewScanner(stdin)
	for sc.Scan() {
		line := sc.Text()
		if len(line) > proto.MaxInputLine {
			return fmt.Errorf("line longer than %d bytes", proto.MaxInputLine)
		}
		if err := l.send(ch, proto.InputLine{Text: line}); err != nil {
			return err
		}
	}
	return sc.Err()
}

// rawInput turns terminal bytes into INPUT_KEY messages, as the PSP's raw
// mode does. Ctrl-] quits.
func (l *link) rawInput(ch uint8) error {
	buf := make([]byte, 256)
	for {
		n, err := stdin.Read(buf)
		if err != nil {
			return err
		}
		keys, quit := parseKeys(buf[:n])
		var msgs []proto.Payload
		for _, k := range keys {
			msgs = append(msgs, k)
		}
		if len(msgs) > 0 {
			if err := l.send(ch, msgs...); err != nil {
				return err
			}
		}
		if quit {
			return errQuit
		}
	}
}

// parseKeys decodes one read from a raw-mode terminal.
func parseKeys(b []byte) (keys []proto.InputKey, quit bool) {
	arrows := map[byte]uint8{'A': proto.KeyUp, 'B': proto.KeyDown, 'C': proto.KeyRight, 'D': proto.KeyLeft,
		'H': proto.KeyHome, 'F': proto.KeyEnd}
	tilde := map[byte]uint8{'2': proto.KeyInsert, '3': proto.KeyDelete, '5': proto.KeyPageUp, '6': proto.KeyPageDown}
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == 0x1d: // Ctrl-]
			return keys, true
		case c == 0x1b && i+2 < len(b) && (b[i+1] == '[' || b[i+1] == 'O'):
			if k, ok := arrows[b[i+2]]; ok {
				keys = append(keys, proto.InputKey{Key: k})
				i += 2
				continue
			}
			if k, ok := tilde[b[i+2]]; ok && i+3 < len(b) && b[i+3] == '~' {
				keys = append(keys, proto.InputKey{Key: k})
				i += 3
				continue
			}
			keys = append(keys, proto.InputKey{Key: proto.KeyEsc})
		case c == 0x1b && i+1 < len(b) && b[i+1] >= 0x20 && b[i+1] < 0x7F:
			keys = append(keys, proto.InputKey{Key: b[i+1], Mods: proto.ModAlt})
			i++
		case c == proto.KeyEsc, c == proto.KeyTab, c == proto.KeyEnter, c == proto.KeyBackspace:
			keys = append(keys, proto.InputKey{Key: c})
		case c == 0x08:
			keys = append(keys, proto.InputKey{Key: proto.KeyBackspace})
		case c == 0:
			keys = append(keys, proto.InputKey{Key: ' ', Mods: proto.ModCtrl})
		case c < 0x1b:
			keys = append(keys, proto.InputKey{Key: 'a' + c - 1, Mods: proto.ModCtrl})
		case c < 0x20:
			keys = append(keys, proto.InputKey{Key: c + '@', Mods: proto.ModCtrl})
		case c < 0x7F:
			keys = append(keys, proto.InputKey{Key: c})
		default:
			// UTF-8 input has no atlas form; the PSP keyboard cannot type it either.
		}
	}
	return keys, false
}
