// Command benchhub is a development-only, UNENCRYPTED bench server for the M3
// PSP network test. It answers PING and streams BENCH_DATA and nothing else:
// no shell, no agents, no key. It exists so the real hub never needs a
// plaintext mode. Run it on your LAN only; do not expose it to the internet.
//
//	benchhub [-listen :7879]
//
// Framing: len u16 LE | packed messages (docs/PROTOCOL.md §2 without the AEAD).
package main

import (
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"time"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

const (
	maxBenchBytes = 16 << 20
	maxBenchChunk = 16384
	ioTimeout     = 30 * time.Second
)

func main() {
	listen := flag.String("listen", ":7879", "address to listen on (LAN only)")
	flag.Parse()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "benchhub:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Fprintf(os.Stderr, "benchhub: UNENCRYPTED bench server on %s (development only)\n", ln.Addr())
	serve(ctx, ln, os.Stderr)
}

func serve(ctx context.Context, ln net.Listener, log io.Writer) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	conns := map[net.Conn]bool{}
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
			return
		}
		mu.Lock()
		conns[c] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			fmt.Fprintf(log, "benchhub: %s connected\n", c.RemoteAddr())
			err := handle(c)
			fmt.Fprintf(log, "benchhub: %s disconnected (%v)\n", c.RemoteAddr(), err)
			c.Close()
			mu.Lock()
			delete(conns, c)
			mu.Unlock()
		}()
	}
}

func writeFrame(c net.Conn, buf []byte, ch uint8, msgs ...proto.Payload) ([]byte, error) {
	buf = append(buf[:0], 0, 0)
	var err error
	for _, m := range msgs {
		if buf, err = proto.Append(buf, ch, m); err != nil {
			return buf, err
		}
	}
	binary.LittleEndian.PutUint16(buf, uint16(len(buf)-2))
	c.SetWriteDeadline(time.Now().Add(ioTimeout))
	_, err = c.Write(buf)
	return buf, err
}

func handle(c net.Conn) error {
	var (
		hdr   [2]byte
		body  = make([]byte, 0xFFFF)
		out   []byte
		chunk = make([]byte, maxBenchChunk)
		open  = map[uint8]bool{}
	)
	for i := range chunk {
		chunk[i] = byte(i)
	}
	for {
		c.SetReadDeadline(time.Now().Add(ioTimeout))
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			return err
		}
		n := binary.LittleEndian.Uint16(hdr[:])
		if _, err := io.ReadFull(c, body[:n]); err != nil {
			return err
		}
		msgs, err := proto.Parse(body[:n])
		if err != nil {
			return err
		}
		for _, m := range msgs {
			p, err := proto.Decode(m.Type, m.Payload)
			if err != nil {
				return err
			}
			switch req := p.(type) {
			case proto.Ping:
				out, err = writeFrame(c, out, m.Chan, proto.Pong{T: req.T})
			case proto.Open:
				if req.Kind == proto.KindBench {
					open[m.Chan] = true
				} else {
					out, err = writeFrame(c, out, m.Chan, proto.Notify{Level: proto.LevelErr, Text: "benchhub serves bench only"})
				}
			case proto.Close:
				delete(open, m.Chan)
			case proto.BenchReq:
				if !open[m.Chan] || req.Chunk == 0 || req.Chunk > maxBenchChunk || req.Bytes > maxBenchBytes {
					out, err = writeFrame(c, out, m.Chan, proto.Notify{Level: proto.LevelErr, Text: "bench: request refused"})
					break
				}
				for left := int(req.Bytes); left > 0 && err == nil; {
					k := min(left, int(req.Chunk))
					out, err = writeFrame(c, out, m.Chan, proto.BenchData{Data: chunk[:k]})
					left -= k
				}
				if err == nil {
					out, err = writeFrame(c, out, m.Chan, proto.BenchDone{})
				}
			default:
				return fmt.Errorf("message type %#02x is not served here", m.Type)
			}
			if err != nil {
				return err
			}
		}
	}
}
