package term

import (
	"testing"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

// pspView mimics the PSP: applies frames, ACKs the seq it holds.
type pspView struct {
	cells []proto.Cell
	seq   uint16
	have  bool
}

func (v *pspView) apply(t *testing.T, msgs []proto.Payload, cols, rows int) uint16 {
	t.Helper()
	for _, m := range msgs {
		switch m := m.(type) {
		case proto.ScreenFull:
			v.cells = append([]proto.Cell(nil), m.Cells...)
			v.seq, v.have = m.Seq, true
		case proto.ScreenDiff:
			if !v.have || m.BaseSeq != v.seq {
				return v.seq // drop, ACK what we hold
			}
			if err := proto.ApplyRuns(v.cells, cols, rows, m.Runs); err != nil {
				t.Fatal(err)
			}
			v.seq = m.Seq
		}
	}
	return v.seq
}

func grid(cols, rows int, text string) []proto.Cell {
	g := make([]proto.Cell, cols*rows)
	for i := range g {
		g[i] = proto.Cell{Ch: ' ', Attr: 1}
		if i < len(text) {
			g[i].Ch = text[i]
		}
	}
	return g
}

func TestFramerFullThenDiffs(t *testing.T) {
	const cols, rows = 10, 3
	f := NewFramer(cols, rows)
	var psp pspView
	cur := proto.Cursor{Col: 1, Visible: true}

	msgs := f.Next(grid(cols, rows, "hello"), cur)
	if _, ok := msgs[0].(proto.ScreenFull); !ok || len(msgs) != 2 {
		t.Fatalf("first frame %T, want SCREEN_FULL + CURSOR", msgs[0])
	}
	if f.Next(grid(cols, rows, "hello!"), cur) != nil {
		t.Fatal("second frame sent while the first is in flight")
	}
	f.Ack(psp.apply(t, msgs, cols, rows))

	if f.Next(grid(cols, rows, "hello"), cur) != nil {
		t.Fatal("frame sent although nothing changed")
	}
	next := grid(cols, rows, "hello world")
	msgs = f.Next(next, cur)
	d, ok := msgs[0].(proto.ScreenDiff)
	if !ok {
		t.Fatalf("got %T, want SCREEN_DIFF", msgs[0])
	}
	if d.BaseSeq != 1 || d.Seq != 2 {
		t.Errorf("diff seq %d base %d, want 2 base 1", d.Seq, d.BaseSeq)
	}
	f.Ack(psp.apply(t, msgs, cols, rows))
	if !equalCells(psp.cells, next) {
		t.Error("PSP grid differs from the hub's after the diff")
	}

	// A cursor move alone is still a (tiny) frame.
	msgs = f.Next(next, proto.Cursor{Col: 2, Visible: true})
	if d, ok := msgs[0].(proto.ScreenDiff); !ok || len(d.Runs) != 1 {
		t.Errorf("cursor-only frame: %#v", msgs[0])
	}
}

func TestFramerResyncsAfterWrongAck(t *testing.T) {
	const cols, rows = 10, 3
	f := NewFramer(cols, rows)
	var psp pspView
	f.Ack(psp.apply(t, f.Next(grid(cols, rows, "a"), proto.Cursor{}), cols, rows))

	msgs := f.Next(grid(cols, rows, "ab"), proto.Cursor{})
	psp.seq = 99 // the PSP lost its state somehow
	f.Ack(psp.apply(t, msgs, cols, rows))
	if f.Resyncs != 1 {
		t.Fatalf("resyncs = %d, want 1", f.Resyncs)
	}
	msgs = f.Next(grid(cols, rows, "ab"), proto.Cursor{})
	if _, ok := msgs[0].(proto.ScreenFull); !ok {
		t.Fatalf("after a resync got %T, want SCREEN_FULL", msgs[0])
	}
	f.Ack(psp.apply(t, msgs, cols, rows))
	if !equalCells(psp.cells, grid(cols, rows, "ab")) {
		t.Error("PSP did not recover")
	}
}

func TestFramerPrefersFullWhenDiffIsLarger(t *testing.T) {
	const cols, rows = 10, 3
	f := NewFramer(cols, rows)
	var psp pspView
	f.Ack(psp.apply(t, f.Next(grid(cols, rows, ""), proto.Cursor{}), cols, rows))
	// Every other cell changes: a diff would cost more than the full screen.
	noisy := grid(cols, rows, "")
	for i := 0; i < len(noisy); i += 2 {
		noisy[i] = proto.Cell{Ch: byte('a' + i%26), Attr: byte(i % 7)}
	}
	if _, ok := f.Next(noisy, proto.Cursor{})[0].(proto.ScreenFull); !ok {
		t.Error("expected SCREEN_FULL for a diff larger than the screen")
	}
}
