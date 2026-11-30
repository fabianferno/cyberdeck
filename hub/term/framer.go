package term

import "github.com/fabianferno/cyberdeck/hub/proto"

// Framer decides what to send for one grid view (docs/PROTOCOL.md §4 and
// SPEC.md principle 2): at most one frame in flight, every diff against the
// state the PSP last ACKed, a SCREEN_FULL when there is no such state or a
// diff would be larger. Intermediate states are never queued: the caller
// asks for a frame only when nothing is in flight and passes the latest grid.
//
// ACK rule: the PSP ACKs the seq it now holds. An ACK for the frame in flight
// confirms it; any other seq means the PSP dropped a diff (its base did not
// match) and the next frame is a SCREEN_FULL.
//
// Framer is not safe for concurrent use.
type Framer struct {
	cols, rows int

	acked     []proto.Cell
	ackedCur  proto.Cursor
	ackedSeq  uint16
	haveAcked bool

	inflight    bool
	inflightSeq uint16
	sent        []proto.Cell
	sentCur     proto.Cursor

	seq uint16

	// Counters for the status bar and logs.
	Fulls, Diffs, Resyncs int
}

func NewFramer(cols, rows int) *Framer {
	return &Framer{
		cols: cols, rows: rows,
		acked: make([]proto.Cell, cols*rows),
		sent:  make([]proto.Cell, cols*rows),
	}
}

// InFlight reports whether a frame is waiting for its ACK.
func (f *Framer) InFlight() bool { return f.inflight }

// Next returns the messages for one frame showing cells and cur, or nil if
// a frame is in flight or the PSP already shows exactly this state. The
// caller sends the messages packed into one frame.
func (f *Framer) Next(cells []proto.Cell, cur proto.Cursor) []proto.Payload {
	if f.inflight {
		return nil
	}
	if f.haveAcked && cur == f.ackedCur && equalCells(cells, f.acked) {
		return nil
	}
	f.seq++
	if f.seq == 0 {
		f.seq = 1 // 0 is never a frame, so an ACK of 0 always means "resync"
	}
	var screen proto.Payload
	full := proto.ScreenFull{Seq: f.seq, Cols: uint8(f.cols), Rows: uint8(f.rows), Cells: cells}
	if f.haveAcked {
		runs := proto.AppendDiffRuns(nil, f.acked, cells, f.cols, f.rows)
		if 4+len(runs) < 4+2*len(cells) {
			screen = proto.ScreenDiff{Seq: f.seq, BaseSeq: f.ackedSeq, Runs: runs}
			f.Diffs++
		}
	}
	if screen == nil {
		screen = full
		f.Fulls++
	}
	copy(f.sent, cells)
	f.sentCur = cur
	f.inflight = true
	f.inflightSeq = f.seq
	return []proto.Payload{screen, cur}
}

// Ack records an ACK from the PSP.
func (f *Framer) Ack(seq uint16) {
	if f.inflight && seq == f.inflightSeq {
		f.acked, f.sent = f.sent, f.acked
		f.ackedCur = f.sentCur
		f.ackedSeq = seq
		f.haveAcked = true
		f.inflight = false
		return
	}
	// The PSP holds something other than what we think: start over.
	f.haveAcked = false
	f.inflight = false
	f.Resyncs++
}

// Reset forgets the PSP's state (for example after a reconnect).
func (f *Framer) Reset() {
	f.haveAcked = false
	f.inflight = false
}

func equalCells(a, b []proto.Cell) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
