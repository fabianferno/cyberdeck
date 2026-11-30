package server

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

var testPSK = []byte("0123456789abcdef0123456789abcdef")

// startServer runs a real server on a loopback TCP port.
func startServer(t *testing.T, mod func(*Config)) string {
	t.Helper()
	cfg := Config{PSK: testPSK, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if mod != nil {
		mod(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ln.Addr().String()
}

// client is a test peer speaking the real protocol.
type client struct {
	t    *testing.T
	raw  net.Conn
	conn *proto.Conn
	pend []proto.Msg
}

func dialRaw(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	raw := dialRaw(t, addr)
	conn, err := proto.ClientHandshake(raw, testPSK, rand.Reader)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	return &client{t: t, raw: raw, conn: conn}
}

func (c *client) send(ch uint8, msgs ...proto.Payload) {
	c.t.Helper()
	var buf []byte
	var err error
	for _, m := range msgs {
		if buf, err = proto.Append(buf, ch, m); err != nil {
			c.t.Fatal(err)
		}
	}
	if err := c.conn.WriteFrame(buf); err != nil {
		c.t.Fatal(err)
	}
}

// next returns the next message from the hub, decoded.
func (c *client) next() (uint8, proto.Payload) {
	c.t.Helper()
	for len(c.pend) == 0 {
		plain, err := c.conn.ReadFrame()
		if err != nil {
			c.t.Fatalf("read: %v", err)
		}
		msgs, err := proto.Parse(append([]byte(nil), plain...))
		if err != nil {
			c.t.Fatal(err)
		}
		c.pend = msgs
	}
	m := c.pend[0]
	c.pend = c.pend[1:]
	p, err := proto.Decode(m.Type, m.Payload)
	if err != nil {
		c.t.Fatal(err)
	}
	return m.Chan, p
}

// expectClosed asserts the hub closes the connection without sending anything more.
func expectClosed(t *testing.T, raw net.Conn, within time.Duration) {
	t.Helper()
	raw.SetReadDeadline(time.Now().Add(within))
	n, err := raw.Read(make([]byte, 64))
	if n != 0 || err == nil {
		t.Fatalf("hub sent %d bytes instead of closing", n)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("connection still open after %v", within)
	}
}

func TestPingIsAnsweredWithPongOnSameChannel(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(7, proto.Ping{T: 4242})
	ch, p := c.next()
	if ch != 7 || p != (proto.Pong{T: 4242}) {
		t.Errorf("got chan %d %#v, want chan 7 Pong{4242}", ch, p)
	}
}

func TestWrongPSKIsRejected(t *testing.T) {
	raw := dialRaw(t, startServer(t, nil))
	_, err := proto.ClientHandshake(raw, []byte("ffffffffffffffffffffffffffffffff"), rand.Reader)
	if !errors.Is(err, proto.ErrHandshake) {
		t.Fatalf("err = %v, want ErrHandshake", err)
	}
}

func TestSilentConnectionIsDroppedAfterHandshakeTimeout(t *testing.T) {
	addr := startServer(t, func(c *Config) { c.HandshakeTimeout = 100 * time.Millisecond })
	raw := dialRaw(t, addr)
	start := time.Now()
	expectClosed(t, raw, 3*time.Second)
	if d := time.Since(start); d < 80*time.Millisecond {
		t.Errorf("dropped after %v, before the handshake timeout", d)
	}
}

func TestGarbageHelloIsDroppedWithoutReply(t *testing.T) {
	raw := dialRaw(t, startServer(t, nil))
	raw.Write(make([]byte, proto.HelloSize)) // wrong magic
	expectClosed(t, raw, 3*time.Second)
}

func TestIdleConnectionIsDroppedAfterIdleTimeout(t *testing.T) {
	addr := startServer(t, func(c *Config) { c.IdleTimeout = 150 * time.Millisecond })
	c := dial(t, addr)
	c.send(0, proto.Ping{T: 1})
	c.next()
	start := time.Now()
	expectClosed(t, c.raw, 3*time.Second)
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("dropped after %v, before the idle timeout", d)
	}
}

func TestHandshakeAttemptsAreRateLimitedPerIP(t *testing.T) {
	addr := startServer(t, func(c *Config) { c.HandshakeBurst = 2; c.HandshakeWindow = time.Minute })
	dial(t, addr)
	dial(t, addr)
	// The third attempt inside the window is cut off before any handshake reply.
	raw := dialRaw(t, addr)
	expectClosed(t, raw, 3*time.Second)
}

func TestMalformedMessageClosesConnection(t *testing.T) {
	c := dial(t, startServer(t, nil))
	// PING with a 1-byte payload
	if err := c.conn.WriteFrame([]byte{proto.TypePing, 0, 1, 0, 0xAA}); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c.raw, 3*time.Second)
}

func TestTamperedFrameClosesConnection(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.raw.Write([]byte{20, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20})
	expectClosed(t, c.raw, 3*time.Second)
}

// collectBench reads until BENCH_DONE and returns the data chunk sizes.
func collectBench(c *client, wantChan uint8) (chunks []int, others []proto.Payload) {
	c.t.Helper()
	for {
		ch, p := c.next()
		switch m := p.(type) {
		case proto.BenchData:
			if ch != wantChan {
				c.t.Fatalf("BENCH_DATA on chan %d, want %d", ch, wantChan)
			}
			chunks = append(chunks, len(m.Data))
		case proto.BenchDone:
			if ch != wantChan {
				c.t.Fatalf("BENCH_DONE on chan %d, want %d", ch, wantChan)
			}
			return chunks, others
		default:
			others = append(others, p)
		}
	}
}

func TestBenchStreamsExactlyTheRequestedBytesInChunks(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(3, proto.Open{Kind: proto.KindBench}, proto.BenchReq{Bytes: 10_000, Chunk: 512})
	chunks, _ := collectBench(c, 3)
	total := 0
	for i, n := range chunks {
		total += n
		if n > 512 || n == 0 {
			t.Errorf("chunk %d is %d bytes, want 1..512", i, n)
		}
	}
	if total != 10_000 {
		t.Errorf("received %d bytes, want 10000", total)
	}
	if len(chunks) != 20 { // 19 full chunks + 272
		t.Errorf("received %d chunks, want 20", len(chunks))
	}
}

func TestPingIsAnsweredWhileBenchIsStreaming(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(1, proto.Open{Kind: proto.KindBench}, proto.BenchReq{Bytes: 8 << 20, Chunk: 1024})
	c.send(0, proto.Ping{T: 99})
	seenData, pongAfter := 0, -1
	for {
		_, p := c.next()
		switch p.(type) {
		case proto.BenchData:
			seenData++
		case proto.Pong:
			pongAfter = seenData
		case proto.BenchDone:
			if pongAfter < 0 {
				t.Fatal("no PONG received")
			}
			if pongAfter >= seenData {
				t.Errorf("PONG arrived only after all %d data chunks: bench blocks the connection", seenData)
			}
			return
		}
	}
}

func TestBenchRequestsOutsideLimitsGetAnErrorNotData(t *testing.T) {
	addr := startServer(t, func(c *Config) { c.MaxBenchBytes = 1000 })
	for name, req := range map[string]proto.BenchReq{
		"zero chunk":     {Bytes: 100, Chunk: 0},
		"too many bytes": {Bytes: 1001, Chunk: 100},
		"huge chunk":     {Bytes: 100, Chunk: 60000},
	} {
		t.Run(name, func(t *testing.T) {
			c := dial(t, addr)
			c.send(1, proto.Open{Kind: proto.KindBench}, req)
			_, p := c.next()
			n, ok := p.(proto.Notify)
			if !ok || n.Level != proto.LevelErr {
				t.Fatalf("got %#v, want an error NOTIFY", p)
			}
		})
	}
}

func TestBenchOnUnopenedChannelGetsAnError(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(5, proto.BenchReq{Bytes: 100, Chunk: 10})
	_, p := c.next()
	if n, ok := p.(proto.Notify); !ok || n.Level != proto.LevelErr {
		t.Fatalf("got %#v, want an error NOTIFY", p)
	}
}

func TestOpeningUnsupportedChannelKindGetsAnError(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(1, proto.Open{Kind: proto.KindChat})
	_, p := c.next()
	if n, ok := p.(proto.Notify); !ok || n.Level != proto.LevelErr {
		t.Fatalf("got %#v, want an error NOTIFY", p)
	}
}

func TestClosedChannelStopsAcceptingBench(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(1, proto.Open{Kind: proto.KindBench}, proto.Close{}, proto.BenchReq{Bytes: 100, Chunk: 10})
	_, p := c.next()
	if n, ok := p.(proto.Notify); !ok || n.Level != proto.LevelErr {
		t.Fatalf("got %#v, want an error NOTIFY", p)
	}
}

func TestNewRejectsBadPSK(t *testing.T) {
	if _, err := New(Config{PSK: []byte("short")}); err == nil {
		t.Error("5-byte PSK accepted")
	}
}

func TestLimiterRefillsAfterWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(2, 10*time.Second, func() time.Time { return now })
	if !l.allow("a") || !l.allow("a") {
		t.Fatal("first two attempts refused")
	}
	if l.allow("a") {
		t.Error("third attempt inside the window allowed")
	}
	if !l.allow("b") {
		t.Error("a different IP was refused")
	}
	now = now.Add(11 * time.Second)
	if !l.allow("a") {
		t.Error("attempt after the window refused")
	}
}

func TestLimiterForgetsOldIPs(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(2, 10*time.Second, func() time.Time { return now })
	for i := 0; i < 1000; i++ {
		l.allow(string(rune('a' + i)))
	}
	now = now.Add(11 * time.Second)
	l.allow("fresh")
	if n := len(l.seen); n > 1 {
		t.Errorf("limiter holds %d entries after they all expired", n)
	}
}
