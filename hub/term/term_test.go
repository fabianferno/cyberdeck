package term

import (
	"strings"
	"testing"
	"time"

	"github.com/hinshun/vt10x"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

func TestGlyphModeBits(t *testing.T) {
	vt := vt10x.New(vt10x.WithSize(10, 2))
	vt.Write([]byte("\x1b[1mB\x1b[0m\x1b[7mR\x1b[0mn"))
	vt.Lock()
	defer vt.Unlock()
	if vt.Cell(0, 0).Mode&vtBold == 0 || vt.Cell(0, 0).Mode&vtReverse != 0 {
		t.Errorf("bold cell mode %#x", vt.Cell(0, 0).Mode)
	}
	if vt.Cell(1, 0).Mode&vtReverse == 0 || vt.Cell(1, 0).Mode&vtBold != 0 {
		t.Errorf("reverse cell mode %#x", vt.Cell(1, 0).Mode)
	}
	if vt.Cell(2, 0).Mode&(vtBold|vtReverse) != 0 {
		t.Errorf("plain cell mode %#x", vt.Cell(2, 0).Mode)
	}
}

func cellsOf(t *testing.T, input string, cols, rows int) []proto.Cell {
	t.Helper()
	vt := vt10x.New(vt10x.WithSize(cols, rows))
	vt.Write([]byte(input))
	vt.Lock()
	defer vt.Unlock()
	out := make([]proto.Cell, cols*rows)
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			out[y*cols+x] = cellFromGlyph(vt.Cell(x, y))
		}
	}
	return out
}

func TestCellsFromEscapes(t *testing.T) {
	c := cellsOf(t, "a\x1b[31mr\x1b[42mg\x1b[0m\x1b[7mv\x1b[0m\x1b[1;38;5;196mx\x1b[0m─", 8, 1)
	want := []proto.Cell{
		{Ch: 'a', Attr: proto.Attr(palFg, palBg, false)},
		{Ch: 'r', Attr: proto.Attr(palErr, palBg, false)},
		{Ch: 'g', Attr: proto.Attr(palErr, palAccent, false)},
		{Ch: 'v', Attr: proto.Attr(palBg, palFg, false)},
		{Ch: 'x', Attr: proto.Attr(palErr, palBg, true)},
		{Ch: proto.GlyphHLine, Attr: proto.Attr(palFg, palBg, false)},
		{Ch: ' ', Attr: proto.Attr(palFg, palBg, false)},
	}
	for i, w := range want {
		if c[i] != w {
			t.Errorf("cell %d = %+v, want %+v", i, c[i], w)
		}
	}
}

func TestDECLineDrawing(t *testing.T) {
	c := cellsOf(t, "\x1b(0lqk\x1b(B", 4, 1)
	if c[0].Ch != proto.GlyphCornerTL || c[1].Ch != proto.GlyphHLine || c[2].Ch != proto.GlyphCornerTR {
		t.Errorf("got %#x %#x %#x", c[0].Ch, c[1].Ch, c[2].Ch)
	}
}

func TestKeyBytes(t *testing.T) {
	for _, c := range []struct {
		key, mods uint8
		app       bool
		want      string
	}{
		{'a', 0, false, "a"},
		{'c', proto.ModCtrl, false, "\x03"},
		{'C', proto.ModCtrl, false, "\x03"},
		{'[', proto.ModCtrl, false, "\x1b"},
		{'x', proto.ModAlt, false, "\x1bx"},
		{proto.KeyEnter, 0, false, "\r"},
		{proto.KeyTab, 0, false, "\t"},
		{proto.KeyEsc, 0, false, "\x1b"},
		{proto.KeyBackspace, 0, false, "\x7f"},
		{proto.KeyUp, 0, false, "\x1b[A"},
		{proto.KeyUp, 0, true, "\x1bOA"},
		{proto.KeyLeft, 0, false, "\x1b[D"},
		{proto.KeyRight, 0, true, "\x1bOC"},
		{proto.KeyPageDown, 0, false, "\x1b[6~"},
		{'1', proto.ModCtrl, false, ""},
		{0x01, 0, false, ""},
		{0xFF, 0, false, ""},
	} {
		if got := string(KeyBytes(c.key, c.mods, c.app)); got != c.want {
			t.Errorf("KeyBytes(%#x, %#x, %v) = %q, want %q", c.key, c.mods, c.app, got, c.want)
		}
	}
}

func screenText(cells []proto.Cell, cols int) string {
	var b strings.Builder
	for i, c := range cells {
		if i > 0 && i%cols == 0 {
			b.WriteByte('\n')
		}
		b.WriteByte(c.Ch)
	}
	return b.String()
}

// waitFor polls the session's screen until it contains want.
func waitFor(t *testing.T, s *Session, want string) string {
	t.Helper()
	cols, rows := s.Size()
	cells := make([]proto.Cell, cols*rows)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.Snapshot(cells)
		text := screenText(cells, cols)
		if strings.Contains(text, want) {
			return text
		}
		if time.Now().After(deadline) {
			t.Fatalf("screen never showed %q:\n%s", want, text)
		}
		select {
		case <-s.Dirty():
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func TestShellLineAndKeys(t *testing.T) {
	s, err := Start(Config{Command: []string{"/bin/sh"}, Env: []string{"PS1=$ "}, Cols: 40, Rows: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Line("echo deck-$((40+2))"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, "deck-42")

	// ^C interrupts a running command.
	s.Line("sleep 30")
	time.Sleep(200 * time.Millisecond)
	s.Key('c', proto.ModCtrl)
	s.Line("echo after-$((1+1))")
	waitFor(t, s, "after-2")
}

func TestCloseEndsShell(t *testing.T) {
	s, err := Start(Config{Command: []string{"/bin/sh"}, Cols: 20, Rows: 5})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("shell still running after Close")
	}
	if err := s.Line("echo x"); err == nil {
		t.Error("write after Close succeeded")
	}
}

func TestStartRejectsOversizeGrid(t *testing.T) {
	if _, err := Start(Config{Cols: 61, Rows: 10}); err == nil {
		t.Error("61 columns accepted")
	}
}
