package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/fabianferno/cyberdeck/hub/proto"
	"github.com/fabianferno/cyberdeck/hub/term"
)

// A shellSession holds a PSP's TERM channels across reconnects (SPEC.md
// principle 5, PROTOCOL.md "Sessions"). It is created with the first TERM,
// attached to one connection at a time, and kept for SessionTTL after its
// connection drops so a PSP that lost Wi-Fi can RESUME into the same shell.
type shellSession struct {
	id     [16]byte
	srv    *Server
	ctx    context.Context // cancelled when the session ends
	cancel context.CancelFunc
	wg     sync.WaitGroup // streamers

	mu       sync.Mutex
	terms    map[uint8]*termChan
	conn     *session      // attached connection; nil while detached
	attached chan struct{} // closed and replaced on every attach
	expiry   *time.Timer
	ended    bool
}

// termChan is an open TERM channel: a shell and the goroutine streaming it.
type termChan struct {
	sh    *term.Session
	acks  chan uint16
	reset chan struct{} // the PSP's screen state is unknown (new connection)
}

var errDetached = errors.New("session has no connection")

func (ss *shellSession) short() string { return hex.EncodeToString(ss.id[:4]) }

// newSession creates a session attached to c.
func (s *Server) newSession(c *session) (*shellSession, error) {
	ss := &shellSession{srv: s, terms: map[uint8]*termChan{}, conn: c, attached: make(chan struct{})}
	if _, err := rand.Read(ss.id[:]); err != nil {
		return nil, err
	}
	ss.ctx, ss.cancel = context.WithCancel(s.baseCtx)
	s.smu.Lock()
	s.sessions[ss.id] = ss
	s.smu.Unlock()
	return ss, nil
}

// claim finds the live session with this id for a RESUME and stops its
// expiry, so it cannot end while the SESSION reply is written. The caller
// must then attach a connection (detach restarts the expiry).
func (s *Server) claim(id [16]byte) *shellSession {
	s.smu.Lock()
	ss := s.sessions[id]
	s.smu.Unlock()
	if ss == nil {
		return nil
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.ended {
		return nil
	}
	if ss.expiry != nil {
		if !ss.expiry.Stop() {
			return nil // expire() is already running
		}
		ss.expiry = nil
	}
	return ss
}

// attach makes c the session's connection and has every open shell send a
// SCREEN_FULL on it. It is called after SESSION has been sent on c, so no
// frame overtakes it. A session attached to another connection is taken
// over: the old link is a dead one the hub has not noticed yet (the PSP
// only reconnects after losing it).
func (ss *shellSession) attach(c *session) {
	ss.mu.Lock()
	old := ss.conn
	ss.conn = c
	if ss.expiry != nil {
		ss.expiry.Stop()
		ss.expiry = nil
	}
	close(ss.attached)
	ss.attached = make(chan struct{})
	for _, t := range ss.terms {
		select {
		case t.reset <- struct{}{}:
		default:
		}
	}
	ss.mu.Unlock()
	if old != nil && old != c {
		old.log.Info("connection replaced by a resumed one")
		old.raw.Close()
	}
}

// detach is called when connection c ends. The session lives on for
// SessionTTL, then its shells are hung up.
func (ss *shellSession) detach(c *session) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.conn != c || ss.ended {
		return
	}
	ss.conn = nil
	ss.expiry = time.AfterFunc(ss.srv.cfg.SessionTTL, ss.expire)
}

func (ss *shellSession) expire() {
	ss.mu.Lock()
	if ss.conn != nil || ss.ended {
		ss.mu.Unlock()
		return
	}
	ss.mu.Unlock()
	ss.srv.cfg.Audit.Record("-", "session.expire", 0, ss.short())
	ss.srv.cfg.Logger.Info("session expired", "session", ss.short())
	ss.end()
}

// end hangs up every shell and forgets the session.
func (ss *shellSession) end() {
	ss.mu.Lock()
	if ss.ended {
		ss.mu.Unlock()
		return
	}
	ss.ended = true
	if ss.expiry != nil {
		ss.expiry.Stop()
	}
	terms := ss.terms
	ss.terms = map[uint8]*termChan{}
	ss.mu.Unlock()
	ss.srv.smu.Lock()
	delete(ss.srv.sessions, ss.id)
	ss.srv.smu.Unlock()
	ss.cancel()
	for ch, t := range terms {
		t.sh.Close()
		ss.srv.cfg.Audit.Record("-", "term.close", ch, "session ended")
	}
	ss.wg.Wait()
}

// send writes messages to the attached connection, if any.
func (ss *shellSession) send(ch uint8, msgs ...proto.Payload) error {
	ss.mu.Lock()
	c := ss.conn
	ss.mu.Unlock()
	if c == nil {
		return errDetached
	}
	return c.send(ch, msgs...)
}

// waitAttached returns a channel that is closed once a connection is
// attached (already closed if one is).
func (ss *shellSession) waitAttached() <-chan struct{} {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.conn != nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return ss.attached
}

func (ss *shellSession) term(ch uint8) *termChan {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.terms[ch]
}

func (ss *shellSession) openTerm(c *session, ch uint8) error {
	cfg := ss.srv.cfg
	ss.mu.Lock()
	n := len(ss.terms)
	ss.mu.Unlock()
	if n > 0 {
		return c.fail(ch, "term: one shell per session")
	}
	if err := cfg.Audit.Record(c.remote, "term.open", ch, ss.short()); err != nil {
		c.log.Error("audit log write failed; shell refused", "err", err)
		return c.fail(ch, "audit log unavailable: shell refused")
	}
	sh, err := term.Start(term.Config{Command: cfg.Shell, Cols: cfg.TermCols, Rows: cfg.TermRows})
	if err != nil {
		c.log.Error("starting shell", "err", err)
		return c.fail(ch, "term: could not start the shell")
	}
	t := &termChan{sh: sh, acks: make(chan uint16, 4), reset: make(chan struct{}, 1)}
	ss.mu.Lock()
	ss.terms[ch] = t
	ss.mu.Unlock()
	c.log.Info("term opened", "chan", ch, "session", ss.short())
	if len(cfg.Macros) > 0 {
		// Before the streamer starts, so the menu is there with the first frame.
		if err := c.send(ch, proto.Macros{Macros: cfg.Macros}); err != nil {
			c.log.Info("sending macros", "err", err)
		}
	}
	ss.wg.Add(1)
	go func() {
		defer ss.wg.Done()
		ss.streamTerm(ch, t)
	}()
	return nil
}

func (ss *shellSession) closeTerm(ch uint8, remote, why string) {
	ss.mu.Lock()
	t := ss.terms[ch]
	delete(ss.terms, ch)
	ss.mu.Unlock()
	if t == nil {
		return
	}
	t.sh.Close()
	ss.srv.cfg.Audit.Record(remote, "term.close", ch, why)
	ss.srv.cfg.Logger.Info("term closed", "chan", ch, "session", ss.short(), "why", why)
}

// streamTerm sends the shell's screen: at most TermFPS frames per second,
// one frame in flight, each diffed against what the PSP last ACKed.
// Intermediate screens are never queued; a slow link just sees fewer frames.
// While no connection is attached the shell keeps running and nothing is
// sent; a new connection starts with a SCREEN_FULL.
func (ss *shellSession) streamTerm(ch uint8, t *termChan) {
	cols, rows := t.sh.Size()
	f := term.NewFramer(cols, rows)
	cells := make([]proto.Cell, cols*rows)
	interval := time.Second / time.Duration(ss.srv.cfg.TermFPS)
	var last time.Time
	var timer *time.Timer
	var wait <-chan time.Time
	var detached <-chan struct{} // non-nil while waiting for a connection
	pending := true              // the first frame
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if pending && detached == nil && !f.InFlight() && wait == nil {
			if d := interval - time.Since(last); d > 0 {
				timer = time.NewTimer(d)
				wait = timer.C
			} else {
				cur := t.sh.Snapshot(cells)
				if msgs := f.Next(cells, cur); msgs != nil {
					if ss.send(ch, msgs...) != nil {
						f.Reset()
						detached = ss.waitAttached()
						continue
					}
					last = time.Now()
				}
				pending = false
			}
		}
		select {
		case <-ss.ctx.Done():
			return
		case <-detached:
			detached = nil
			f.Reset()
			pending = true
		case <-t.reset:
			f.Reset()
			pending = true
		case <-t.sh.Dirty():
			pending = true
		case seq := <-t.acks:
			f.Ack(seq)
			pending = true // the screen may have changed while the frame was in flight
		case <-wait:
			wait = nil
		case <-t.sh.Done():
			// Show the final screen, then tell the PSP the shell is gone.
			if !f.InFlight() {
				cur := t.sh.Snapshot(cells)
				if msgs := f.Next(cells, cur); msgs != nil {
					ss.send(ch, msgs...)
				}
			}
			ss.send(ch, proto.Notify{Level: proto.LevelWarn, Text: "shell exited"})
			go ss.closeTerm(ch, "-", "shell exited")
			return
		}
	}
}

// closeAllSessions ends every session (server shutdown).
func (s *Server) closeAllSessions() {
	s.smu.Lock()
	var all []*shellSession
	for _, ss := range s.sessions {
		all = append(all, ss)
	}
	s.smu.Unlock()
	for _, ss := range all {
		ss.end()
	}
}
