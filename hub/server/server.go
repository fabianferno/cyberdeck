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

	"github.com/fabianferno/cyberdeck/hub/proto"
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
	sess := &session{srv: s, raw: c, conn: pc, log: log, channels: map[uint8]uint8{}, benching: map[uint8]bool{}}
	err = sess.run(ctx)
	cancel()
	c.Close() // unblocks any bench writer
	sess.wg.Wait()
	if err != nil && !errors.Is(err, io.EOF) {
		log.Info("disconnected", "reason", err.Error())
	} else {
		log.Info("disconnected")
	}
}

// session is one authenticated connection.
type session struct {
	srv  *Server
	raw  net.Conn
	conn *proto.Conn
	log  *slog.Logger
	wg   sync.WaitGroup

	wmu  sync.Mutex // serialises frames from the read loop and bench writers
	wbuf []byte

	mu       sync.Mutex
	channels map[uint8]uint8 // chan -> kind
	benching map[uint8]bool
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
		if m.Kind != proto.KindBench {
			return s.fail(ch, "channel kind not supported yet")
		}
		s.mu.Lock()
		s.channels[ch] = m.Kind
		s.mu.Unlock()
	case proto.Close:
		s.mu.Lock()
		delete(s.channels, ch)
		s.mu.Unlock()
	case proto.BenchReq:
		return s.startBench(ctx, ch, m)
	}
	// Anything else is valid but has no handler yet (RESUME, PONG, …).
	return nil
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
