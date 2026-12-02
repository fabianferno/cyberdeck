package server

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/audit"
	"github.com/fabianferno/cyberdeck/hub/proto"
)

// syncBuffer is a goroutine-safe audit sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) events(t *testing.T) []audit.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []audit.Event
	for _, line := range bytes.Split(bytes.TrimSpace(s.b.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var e audit.Event
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func startTermServer(t *testing.T, mod func(*Config)) (string, *syncBuffer) {
	t.Helper()
	sink := &syncBuffer{}
	addr := startServer(t, func(c *Config) {
		c.Shell = []string{"/bin/sh"}
		c.TermCols, c.TermRows = 40, 8
		c.TermFPS = 50
		c.Audit = audit.New(sink)
		if mod != nil {
			mod(c)
		}
	})
	return addr, sink
}

// termView is the test's stand-in for the PSP's screen.c: it applies frames,
// ACKs the seq it holds, and can be asked to wait for text.
type termView struct {
	c          *client
	ch         uint8
	cols, rows int
	cells      []proto.Cell
	seq        uint16
	have       bool
	cursor     proto.Cursor
	notes      []string
	frames     int
	session    proto.Session
	sessions   int
	macros     []proto.Macro
}

func openTerm(t *testing.T, c *client, ch uint8) *termView {
	c.send(ch, proto.Open{Kind: proto.KindTerm})
	return &termView{c: c, ch: ch}
}

// step reads one message and handles it. It returns false for a NOTIFY.
func (v *termView) step(t *testing.T) {
	t.Helper()
	ch, p := v.c.next()
	if m, ok := p.(proto.Session); ok && ch == 0 {
		v.session = m
		v.sessions++
		return
	}
	if ch != v.ch {
		t.Fatalf("message on channel %d, want %d", ch, v.ch)
	}
	switch m := p.(type) {
	case proto.ScreenFull:
		v.cols, v.rows = int(m.Cols), int(m.Rows)
		v.cells = append([]proto.Cell(nil), m.Cells...)
		v.seq, v.have = m.Seq, true
		v.frames++
		v.c.send(v.ch, proto.Ack{Seq: v.seq})
	case proto.ScreenDiff:
		v.frames++
		if v.have && m.BaseSeq == v.seq {
			if err := proto.ApplyRuns(v.cells, v.cols, v.rows, m.Runs); err != nil {
				t.Fatal(err)
			}
			v.seq = m.Seq
		}
		v.c.send(v.ch, proto.Ack{Seq: v.seq})
	case proto.Cursor:
		v.cursor = m
	case proto.Notify:
		v.notes = append(v.notes, m.Text)
	case proto.Macros:
		v.macros = m.Macros
	default:
		t.Fatalf("unexpected %#v", p)
	}
}

func (v *termView) text() string {
	var b strings.Builder
	for i, c := range v.cells {
		if i > 0 && i%v.cols == 0 {
			b.WriteByte('\n')
		}
		b.WriteByte(c.Ch)
	}
	return b.String()
}

func (v *termView) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(v.text(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("screen never showed %q:\n%s", want, v.text())
		}
		v.c.raw.SetReadDeadline(time.Now().Add(5 * time.Second))
		v.step(t)
	}
}

func TestTermRunsCommandsAndStreamsDiffs(t *testing.T) {
	addr, sink := startTermServer(t, nil)
	c := dial(t, addr)
	v := openTerm(t, c, 2)
	for v.frames == 0 {
		v.step(t) // SESSION, then the first frame, always a SCREEN_FULL
	}
	if v.cols != 40 || v.rows != 8 {
		t.Fatalf("grid %dx%d, want 40x8", v.cols, v.rows)
	}
	c.send(2, proto.InputLine{Text: "echo deck-$((40+2))"})
	v.waitFor(t, "deck-42")

	c.send(2, proto.InputLine{Text: "sleep 30"})
	time.Sleep(200 * time.Millisecond)
	c.send(2, proto.InputKey{Key: 'c', Mods: proto.ModCtrl})
	c.send(2, proto.InputLine{Text: "echo aft''er"})
	v.waitFor(t, "after") // the echoed command line reads aft''er

	var actions []string
	for _, e := range sink.events(t) {
		if e.Action == "session.new" || e.Action == "term.open" {
			e.Detail = "" // the session id
		}
		actions = append(actions, e.Action+":"+e.Detail)
	}
	got := strings.Join(actions, " | ")
	want := "session.new: | term.open: | term.line:echo deck-$((40+2)) | term.line:sleep 30 | term.key:^c | term.line:echo aft''er"
	if got != want {
		t.Errorf("audit log:\n got %s\nwant %s", got, want)
	}
}

func TestTermKeepsOneFrameInFlight(t *testing.T) {
	addr, _ := startTermServer(t, nil)
	c := dial(t, addr)
	c.send(2, proto.Open{Kind: proto.KindTerm})
	// Read the first frame but do not ACK it; make lots of output.
	_, p := c.next()
	if _, ok := p.(proto.Session); ok {
		_, p = c.next()
	}
	if _, ok := p.(proto.ScreenFull); !ok {
		t.Fatalf("got %#v, want SCREEN_FULL", p)
	}
	c.next() // CURSOR
	c.send(2, proto.InputLine{Text: "i=0; while [ $i -lt 200 ]; do echo line$i; i=$((i+1)); done"})
	c.raw.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if _, err := c.conn.ReadFrame(); err == nil {
		t.Fatal("hub sent another frame before the first was ACKed")
	}
	// The connection is unusable after a read timeout, so start over to check
	// that the latest state (not every intermediate one) arrives after an ACK.
	c2 := dial(t, addr)
	v := openTerm(t, c2, 1)
	for v.frames == 0 {
		v.step(t)
	}
	c2.send(1, proto.InputLine{Text: "i=0; while [ $i -lt 300 ]; do echo line$i; i=$((i+1)); done; echo done-$((1+1))"})
	v.waitFor(t, "done-2")
	if v.frames > 40 {
		t.Errorf("%d frames for 300 lines of output; intermediate states should be dropped", v.frames)
	}
}

func TestTermExitNotifies(t *testing.T) {
	addr, sink := startTermServer(t, nil)
	c := dial(t, addr)
	v := openTerm(t, c, 3)
	for v.frames == 0 {
		v.step(t)
	}
	c.send(3, proto.InputLine{Text: "exit"})
	deadline := time.Now().Add(5 * time.Second)
	for len(v.notes) == 0 && time.Now().Before(deadline) {
		v.step(t)
	}
	if len(v.notes) != 1 || v.notes[0] != "shell exited" {
		t.Fatalf("notes %q, want [shell exited]", v.notes)
	}
	time.Sleep(100 * time.Millisecond)
	evs := sink.events(t)
	if last := evs[len(evs)-1]; last.Action != "term.close" {
		t.Errorf("last audit event %+v, want term.close", last)
	}
	// The channel is gone: input now gets an error.
	c.send(3, proto.InputLine{Text: "id"})
	_, p := c.next()
	if n, ok := p.(proto.Notify); !ok || n.Level != proto.LevelErr {
		t.Errorf("got %#v, want an error NOTIFY", p)
	}
}

func TestTermOnePerConnectionAndInputNeedsOpenChannel(t *testing.T) {
	addr, _ := startTermServer(t, nil)
	c := dial(t, addr)
	c.send(9, proto.InputLine{Text: "id"})
	if _, p := c.next(); p.(proto.Notify).Level != proto.LevelErr {
		t.Fatalf("input on an unopened channel: %#v", p)
	}
	v := openTerm(t, c, 1)
	for v.frames == 0 {
		v.step(t)
	}
	c.send(2, proto.Open{Kind: proto.KindTerm})
	for {
		ch, p := c.next()
		if n, ok := p.(proto.Notify); ok {
			if ch != 2 || n.Level != proto.LevelErr {
				t.Fatalf("got %#v on %d", n, ch)
			}
			break
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, bytes.ErrTooLarge }

func TestTermRefusedWhenAuditLogFails(t *testing.T) {
	addr := startServer(t, func(c *Config) {
		c.Shell = []string{"/bin/sh"}
		c.Audit = audit.New(failWriter{})
	})
	c := dial(t, addr)
	c.send(1, proto.Open{Kind: proto.KindTerm})
	_, p := c.next()
	if _, ok := p.(proto.Session); ok {
		_, p = c.next()
	}
	if n, ok := p.(proto.Notify); !ok || !strings.Contains(n.Text, "audit") {
		t.Fatalf("got %#v, want an audit error NOTIFY", p)
	}
}

func TestTermSurvivesReconnectWithResume(t *testing.T) {
	addr, sink := startTermServer(t, nil)
	c := dial(t, addr)
	v := openTerm(t, c, 1)
	for v.frames == 0 {
		v.step(t)
	}
	if v.sessions != 1 || v.session.Resumed {
		t.Fatalf("got %d SESSION messages %+v, want one new session first", v.sessions, v.session)
	}
	c.send(1, proto.InputLine{Text: "X=persist$((1+1))"})
	c.send(1, proto.InputLine{Text: "echo set-$X"})
	v.waitFor(t, "set-persist2")
	c.raw.Close() // Wi-Fi drops

	time.Sleep(100 * time.Millisecond)
	c2 := dial(t, addr)
	c2.send(0, proto.Resume{SessionID: v.session.SessionID})
	v2 := &termView{c: c2, ch: 1}
	for v2.frames == 0 {
		v2.step(t)
	}
	if !v2.session.Resumed || v2.session.SessionID != v.session.SessionID {
		t.Fatalf("SESSION after RESUME: %+v", v2.session)
	}
	if !strings.Contains(v2.text(), "set-persist2") {
		t.Errorf("resumed screen lost the old output:\n%s", v2.text())
	}
	c2.send(1, proto.InputLine{Text: "echo again-$X"})
	v2.waitFor(t, "again-persist2") // same shell: the variable is still set

	var actions []string
	for _, e := range sink.events(t) {
		actions = append(actions, e.Action)
	}
	if got := strings.Join(actions, " "); !strings.Contains(got, "session.new term.open") ||
		!strings.Contains(got, "session.resume") {
		t.Errorf("audit actions: %s", got)
	}
}

func TestResumeTakesOverAStillAttachedSession(t *testing.T) {
	addr, _ := startTermServer(t, nil)
	c := dial(t, addr)
	v := openTerm(t, c, 1)
	for v.frames == 0 {
		v.step(t)
	}
	// The PSP gave up on c, but the hub has not noticed yet.
	c2 := dial(t, addr)
	c2.send(0, proto.Resume{SessionID: v.session.SessionID})
	v2 := &termView{c: c2, ch: 1}
	for v2.frames == 0 {
		v2.step(t)
	}
	if !v2.session.Resumed {
		t.Fatal("resume refused")
	}
	expectClosed(t, c.raw, 2*time.Second)
}

func TestResumeOfUnknownSessionStartsAnEmptyOne(t *testing.T) {
	addr, _ := startTermServer(t, func(c *Config) { c.SessionTTL = 50 * time.Millisecond })
	c := dial(t, addr)
	v := openTerm(t, c, 1)
	for v.frames == 0 {
		v.step(t)
	}
	c.raw.Close()
	time.Sleep(300 * time.Millisecond) // longer than SessionTTL: the shell is hung up

	c2 := dial(t, addr)
	c2.send(0, proto.Resume{SessionID: v.session.SessionID})
	_, p := c2.next()
	s, ok := p.(proto.Session)
	if !ok || s.Resumed || s.SessionID == v.session.SessionID {
		t.Fatalf("got %#v, want a new, not-resumed session", p)
	}
	// The PSP then opens a fresh shell in the new session.
	v2 := openTerm(t, c2, 1)
	for v2.frames == 0 {
		v2.step(t)
	}
}

func TestResumeMustBeTheFirstMessage(t *testing.T) {
	addr, _ := startTermServer(t, nil)
	c := dial(t, addr)
	c.send(0, proto.Ping{T: 1}, proto.Resume{})
	c.next() // PONG
	expectClosed(t, c.raw, 2*time.Second)
}

func TestTermSendsMacrosBeforeTheFirstFrame(t *testing.T) {
	macros := []proto.Macro{{Label: "disk", Text: "df -h"}, {Label: "who", Text: "whoami"}}
	addr, _ := startTermServer(t, func(c *Config) { c.Macros = macros })
	c := dial(t, addr)
	c.send(1, proto.Open{Kind: proto.KindTerm})
	for {
		ch, p := c.next()
		switch m := p.(type) {
		case proto.Session:
			continue
		case proto.Macros:
			if ch != 1 || !reflect.DeepEqual(m.Macros, macros) {
				t.Fatalf("MACROS on %d: %+v", ch, m)
			}
			return
		default:
			t.Fatalf("got %T before MACROS", p)
		}
	}
}

func TestTermWithoutMacrosSendsNone(t *testing.T) {
	addr, _ := startTermServer(t, nil)
	v := openTerm(t, dial(t, addr), 1)
	for v.frames == 0 {
		v.step(t)
	}
	if v.macros != nil {
		t.Fatalf("MACROS sent with no macros configured: %+v", v.macros)
	}
}
