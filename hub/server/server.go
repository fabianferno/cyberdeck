// Package server is the hub's network front end: it accepts PSP connections,
// authenticates them and serves channels over the encrypted link.
package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/fabianferno/cyberdeck/hub/audit"
	"github.com/fabianferno/cyberdeck/hub/proto"
	"github.com/fabianferno/cyberdeck/hub/term"
)

// MaxBenchChunk is the largest BENCH_DATA payload the hub will send.
const MaxBenchChunk = 16384

// Config holds the server settings. Zero values take the defaults below.
type Config struct {
	PSK []byte // 32 bytes, shared with the PSP

	HandshakeTimeout time.Duration // unauthenticated connections are dropped after this (3s)
	IdleTimeout      time.Duration // connection is dead after this long without traffic (15s)
	WriteTimeout     time.Duration // a write blocked this long kills the connection (15s)

	HandshakeBurst  int           // handshake attempts allowed per IP per window (10)
	HandshakeWindow time.Duration // (10s)

	MaxBenchBytes uint32 // largest BENCH_REQ honoured (16 MiB)

	// TERM channel. The frame rate stays a setting until the PSP bench
	// numbers (M3) say what the link sustains.
	Shell    []string // argv of the shell; default $SHELL -l
	TermCols int      // 60
	TermRows int      // 26: content rows 1-26; the PSP's line editor and keyboard use 27-32
	TermFPS  int      // frames per second at most (10)

	Audit *audit.Log // every shell action is recorded here; nil disables (tests only)

	Logger *slog.Logger
}

func (c *Config) setDefaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&c.HandshakeTimeout, 3*time.Second)
	def(&c.IdleTimeout, 15*time.Second)
	def(&c.WriteTimeout, 15*time.Second)
	def(&c.HandshakeWindow, 10*time.Second)
	if c.HandshakeBurst == 0 {
		c.HandshakeBurst = 10
	}
	if c.MaxBenchBytes == 0 {
		c.MaxBenchBytes = 16 << 20
	}
	if c.TermCols == 0 {
		c.TermCols = 60
	}
	if c.TermRows == 0 {
		c.TermRows = 26
	}
	if c.TermFPS == 0 {
		c.TermFPS = 10
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

type Server struct {
	cfg Config
	lim *limiter
}

func New(cfg Config) (*Server, error) {
	if len(cfg.PSK) != proto.PSKSize {
		return nil, fmt.Errorf("server: PSK must be %d bytes, got %d", proto.PSKSize, len(cfg.PSK))
	}
	cfg.setDefaults()
	if cfg.TermCols > 60 || cfg.TermRows > 32 || cfg.TermCols < 1 || cfg.TermRows < 1 {
		return nil, fmt.Errorf("server: term size %dx%d must fit 60x32", cfg.TermCols, cfg.TermRows)
	}
	if cfg.TermFPS < 1 || cfg.TermFPS > 60 {
		return nil, fmt.Errorf("server: term_fps %d must be 1-60", cfg.TermFPS)
	}
	return &Server{cfg: cfg, lim: newLimiter(cfg.HandshakeBurst, cfg.HandshakeWindow, time.Now)}, nil
}

// Serve accepts connections on ln until ctx is cancelled, then closes ln and
// every open connection and waits for their handlers to finish.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		conns = map[net.Conn]struct{}{}
	)
	stop := context.AfterFunc(ctx, func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for c := range conns {
			c.Close()
		}
	})
	defer stop()
	defer wg.Wait()

	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		mu.Lock()
		conns[c] = struct{}{}
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.handle(ctx, c)
			c.Close()
			mu.Lock()
			delete(conns, c)
			mu.Unlock()
		}()
	}
}

func (s *Server) handle(ctx context.Context, c net.Conn) {
	ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	log := s.cfg.Logger.With("remote", c.RemoteAddr().String())
	if !s.lim.allow(ip) {
		log.Warn("handshake rate limit exceeded")
		return
	}
	c.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	pc, err := proto.ServerHandshake(c, s.cfg.PSK, rand.Reader)
	if err != nil {
		log.Warn("handshake failed")
		return
	}
	c.SetDeadline(time.Time{})
	log.Info("connected")

	ctx, cancel := context.WithCancel(ctx)
	sess := &session{srv: s, raw: c, conn: pc, log: log, remote: c.RemoteAddr().String(),
		channels: map[uint8]uint8{}, benching: map[uint8]bool{}, terms: map[uint8]*termChan{}}
	err = sess.run(ctx)
	cancel()
	c.Close() // unblocks any bench writer
	sess.closeTerms()
	sess.wg.Wait()
	if err != nil && !errors.Is(err, io.EOF) {
		log.Info("disconnected", "reason", err.Error())
	} else {
		log.Info("disconnected")
	}
}

// session is one authenticated connection.
type session struct {
	srv    *Server
	raw    net.Conn
	conn   *proto.Conn
	log    *slog.Logger
	remote string
	wg     sync.WaitGroup

	wmu  sync.Mutex // serialises frames from the read loop and bench writers
	wbuf []byte

	mu       sync.Mutex
	channels map[uint8]uint8 // chan -> kind
	benching map[uint8]bool
	terms    map[uint8]*termChan
}

// termChan is an open TERM channel: a shell and the goroutine streaming it.
type termChan struct {
	sh     *term.Session
	acks   chan uint16
	cancel context.CancelFunc
}

// send writes the given messages as one frame.
func (s *session) send(ch uint8, msgs ...proto.Payload) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	buf := s.wbuf[:0]
	var err error
	for _, m := range msgs {
		if buf, err = proto.Append(buf, ch, m); err != nil {
			return err
		}
	}
	s.wbuf = buf
	s.raw.SetWriteDeadline(time.Now().Add(s.srv.cfg.WriteTimeout))
	return s.conn.WriteFrame(buf)
}

func (s *session) fail(ch uint8, text string) error {
	return s.send(ch, proto.Notify{Level: proto.LevelErr, Text: text})
}

func (s *session) run(ctx context.Context) error {
	for {
		s.raw.SetReadDeadline(time.Now().Add(s.srv.cfg.IdleTimeout))
		plain, err := s.conn.ReadFrame()
		if err != nil {
			return err
		}
		msgs, err := proto.Parse(plain)
		if err != nil {
			return err
		}
		for _, m := range msgs {
			p, err := proto.Decode(m.Type, m.Payload)
			if err != nil {
				return err
			}
			if err := s.dispatch(ctx, m.Chan, p); err != nil {
				return err
			}
		}
	}
}

func (s *session) dispatch(ctx context.Context, ch uint8, p proto.Payload) error {
	switch m := p.(type) {
	case proto.Ping:
		return s.send(ch, proto.Pong{T: m.T})
	case proto.Open:
		return s.open(ctx, ch, m.Kind)
	case proto.Close:
		s.closeChan(ch)
	case proto.BenchReq:
		return s.startBench(ctx, ch, m)
	case proto.Ack:
		if t := s.term(ch); t != nil {
			select {
			case t.acks <- m.Seq:
			default: // only one frame is ever in flight, so this cannot fill up
			}
		}
	case proto.InputLine:
		t := s.term(ch)
		if t == nil {
			return s.fail(ch, "term: channel not open")
		}
		if err := s.srv.cfg.Audit.Record(s.remote, "term.line", ch, m.Text); err != nil {
			s.log.Error("audit log write failed; input refused", "err", err)
			return s.fail(ch, "audit log unavailable: input refused")
		}
		t.sh.Line(m.Text)
	case proto.InputKey:
		t := s.term(ch)
		if t == nil {
			return s.fail(ch, "term: channel not open")
		}
		if err := s.srv.cfg.Audit.Record(s.remote, "term.key", ch, keyName(m.Key, m.Mods)); err != nil {
			s.log.Error("audit log write failed; input refused", "err", err)
			return s.fail(ch, "audit log unavailable: input refused")
		}
		t.sh.Key(m.Key, m.Mods)
	}
	// Anything else is valid but has no handler yet (RESUME, PONG, …).
	return nil
}

func (s *session) open(ctx context.Context, ch uint8, kind uint8) error {
	s.mu.Lock()
	_, busy := s.channels[ch]
	nTerms := len(s.terms)
	s.mu.Unlock()
	if busy {
		return s.fail(ch, "channel already open")
	}
	switch kind {
	case proto.KindBench:
		s.mu.Lock()
		s.channels[ch] = kind
		s.mu.Unlock()
		return nil
	case proto.KindTerm:
		if nTerms > 0 {
			return s.fail(ch, "term: one shell per connection")
		}
		return s.openTerm(ctx, ch)
	default:
		return s.fail(ch, "channel kind not supported yet")
	}
}

func (s *session) openTerm(ctx context.Context, ch uint8) error {
	cfg := s.srv.cfg
	if err := cfg.Audit.Record(s.remote, "term.open", ch, ""); err != nil {
		s.log.Error("audit log write failed; shell refused", "err", err)
		return s.fail(ch, "audit log unavailable: shell refused")
	}
	sh, err := term.Start(term.Config{Command: cfg.Shell, Cols: cfg.TermCols, Rows: cfg.TermRows})
	if err != nil {
		s.log.Error("starting shell", "err", err)
		return s.fail(ch, "term: could not start the shell")
	}
	tctx, cancel := context.WithCancel(ctx)
	t := &termChan{sh: sh, acks: make(chan uint16, 4), cancel: cancel}
	s.mu.Lock()
	s.channels[ch] = proto.KindTerm
	s.terms[ch] = t
	s.mu.Unlock()
	s.log.Info("term opened", "chan", ch)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.streamTerm(tctx, ch, t)
	}()
	return nil
}

func (s *session) term(ch uint8) *termChan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terms[ch]
}

func (s *session) closeChan(ch uint8) {
	s.mu.Lock()
	t := s.terms[ch]
	delete(s.terms, ch)
	delete(s.channels, ch)
	s.mu.Unlock()
	if t != nil {
		t.cancel()
		t.sh.Close()
		s.srv.cfg.Audit.Record(s.remote, "term.close", ch, "")
		s.log.Info("term closed", "chan", ch)
	}
}

func (s *session) closeTerms() {
	s.mu.Lock()
	var chans []uint8
	for ch := range s.terms {
		chans = append(chans, ch)
	}
	s.mu.Unlock()
	for _, ch := range chans {
		s.closeChan(ch)
	}
}

// streamTerm sends the shell's screen: at most TermFPS frames per second,
// one frame in flight, each diffed against what the PSP last ACKed.
// Intermediate screens are never queued; a slow link just sees fewer frames.
func (s *session) streamTerm(ctx context.Context, ch uint8, t *termChan) {
	cols, rows := t.sh.Size()
	f := term.NewFramer(cols, rows)
	cells := make([]proto.Cell, cols*rows)
	interval := time.Second / time.Duration(s.srv.cfg.TermFPS)
	var last time.Time
	var timer *time.Timer
	var wait <-chan time.Time
	pending := true // the first frame
	for {
		if pending && !f.InFlight() && wait == nil {
			if d := interval - time.Since(last); d > 0 {
				timer = time.NewTimer(d)
				wait = timer.C
			} else {
				cur := t.sh.Snapshot(cells)
				if msgs := f.Next(cells, cur); msgs != nil {
					if s.send(ch, msgs...) != nil {
						return
					}
					last = time.Now()
				}
				pending = false
			}
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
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
					s.send(ch, msgs...)
				}
			}
			s.send(ch, proto.Notify{Level: proto.LevelWarn, Text: "shell exited"})
			go s.closeChan(ch)
			return
		}
	}
}

// keyName renders an INPUT_KEY for the audit log.
func keyName(key, mods uint8) string {
	names := map[uint8]string{proto.KeyTab: "TAB", proto.KeyEnter: "ENTER", proto.KeyEsc: "ESC",
		proto.KeyBackspace: "BKSP", proto.KeyUp: "UP", proto.KeyDown: "DOWN", proto.KeyLeft: "LEFT",
		proto.KeyRight: "RIGHT", proto.KeyHome: "HOME", proto.KeyEnd: "END", proto.KeyPageUp: "PGUP",
		proto.KeyPageDown: "PGDN", proto.KeyDelete: "DEL", proto.KeyInsert: "INS"}
	name, ok := names[key]
	if !ok {
		if key >= 0x20 && key < 0x7F {
			name = string(rune(key))
		} else {
			name = fmt.Sprintf("0x%02x", key)
		}
	}
	prefix := ""
	if mods&proto.ModAlt != 0 {
		prefix += "M-"
	}
	if mods&proto.ModCtrl != 0 {
		prefix += "^"
	}
	return prefix + name
}

func (s *session) startBench(ctx context.Context, ch uint8, req proto.BenchReq) error {
	s.mu.Lock()
	kind, open := s.channels[ch]
	busy := s.benching[ch]
	ok := open && kind == proto.KindBench && !busy &&
		req.Chunk > 0 && req.Chunk <= MaxBenchChunk && req.Bytes <= s.srv.cfg.MaxBenchBytes
	if ok {
		s.benching[ch] = true
	}
	s.mu.Unlock()
	switch {
	case !open || kind != proto.KindBench:
		return s.fail(ch, "bench: channel not open")
	case busy:
		return s.fail(ch, "bench: already running")
	case !ok:
		return s.fail(ch, "bench: request outside limits")
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.benching, ch)
			s.mu.Unlock()
		}()
		chunk := make([]byte, req.Chunk)
		for i := range chunk {
			chunk[i] = byte(i)
		}
		for left := int(req.Bytes); left > 0 && ctx.Err() == nil; {
			n := min(left, len(chunk))
			if s.send(ch, proto.BenchData{Data: chunk[:n]}) != nil {
				return
			}
			left -= n
		}
		s.send(ch, proto.BenchDone{})
	}()
	return nil
}
