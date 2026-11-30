// Command deckcli is a desktop stand-in for the PSP: it speaks the real
// protocol to a hub so the system can be developed and measured without the
// device.
//
//	deckcli -addr host:7878 -key deck.key ping  [-n 5] [-interval 1s]
//	deckcli -addr host:7878 -key deck.key bench [-bytes 262144] [-chunk 1024]
//	deckcli -addr host:7878 -key deck.key term                 interactive shell (Ctrl-] quits)
//	deckcli -addr host:7878 -key deck.key term -line < cmds    run lines, print the final screen
//	deckcli -addr host:7878 -key deck.key agents [-once]       agent list, approvals, notices
//	deckcli -addr host:7878 -key deck.key agents -approve 1 [-note text]   (or -deny / -snooze)
package main

import (
	"context"
	"crypto/rand"
	"errors"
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

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "deckcli:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("deckcli", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:7878", "hub address")
	keyFile := fs.String("key", "deck.key", "pre-shared key file (32 bytes)")
	timeout := fs.Duration("timeout", 15*time.Second, "give up after this long without a reply")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("missing command: ping, bench, term or agents")
	}
	cmd, rest := fs.Arg(0), fs.Args()[1:]

	var op func(*link) error
	switch cmd {
	case "ping":
		sub := flag.NewFlagSet("ping", flag.ContinueOnError)
		n := sub.Int("n", 5, "number of pings")
		interval := sub.Duration("interval", time.Second, "pause between pings")
		if err := sub.Parse(rest); err != nil {
			return err
		}
		op = func(l *link) error {
			_, err := l.pings(ctx, *n, *interval, true)
			return err
		}
	case "bench":
		sub := flag.NewFlagSet("bench", flag.ContinueOnError)
		total := sub.Uint("bytes", 256<<10, "bytes the hub should send")
		chunk := sub.Uint("chunk", 1024, "bytes per BENCH_DATA message")
		if err := sub.Parse(rest); err != nil {
			return err
		}
		if *total > 1<<32-1 || *chunk > 1<<16-1 {
			return errors.New("bench: -bytes or -chunk too large")
		}
		op = func(l *link) error { return l.bench(ctx, uint32(*total), uint16(*chunk)) }
	case "term":
		sub := flag.NewFlagSet("term", flag.ContinueOnError)
		lineMode := sub.Bool("line", false, "send stdin lines as INPUT_LINE and print the final screen")
		settle := sub.Duration("settle", 500*time.Millisecond, "-line: print once no frame has come for this long")
		if err := sub.Parse(rest); err != nil {
			return err
		}
		op = func(l *link) error { return l.term(ctx, *lineMode, *settle) }
	case "agents":
		sub := flag.NewFlagSet("agents", flag.ContinueOnError)
		once := sub.Bool("once", false, "print the current state and exit")
		approve := sub.Uint("approve", 0, "approve this approval id, then exit")
		deny := sub.Uint("deny", 0, "deny this approval id, then exit")
		snooze := sub.Uint("snooze", 0, "snooze this approval id, then exit")
		note := sub.String("note", "", "note sent with the decision")
		if err := sub.Parse(rest); err != nil {
			return err
		}
		decide, id := "", uint(0)
		for name, v := range map[string]uint{"approve": *approve, "deny": *deny, "snooze": *snooze} {
			if v != 0 {
				if decide != "" {
					return errors.New("agents: one of -approve, -deny, -snooze")
				}
				decide, id = name, v
			}
		}
		op = func(l *link) error { return l.agents(ctx, *once, decide, id, *note) }
	default:
		return fmt.Errorf("unknown command %q: want ping, bench, term or agents", cmd)
	}

	psk, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	if len(psk) != proto.PSKSize {
		return fmt.Errorf("%s: key must be %d bytes, found %d", *keyFile, proto.PSKSize, len(psk))
	}
	l, err := dial(ctx, *addr, psk, *timeout, out)
	if err != nil {
		return err
	}
	defer l.raw.Close()
	stop := context.AfterFunc(ctx, func() { l.raw.Close() })
	defer stop()
	return op(l)
}

// link is an authenticated connection to the hub.
type link struct {
	raw     net.Conn
	conn    *proto.Conn
	timeout time.Duration
	out     io.Writer
	start   time.Time
	pending []proto.Msg
	size    int // wire size of the frame the next pending message came in

	wmu sync.Mutex // the reader (ACKs) and the input goroutine both send
}

func dial(ctx context.Context, addr string, psk []byte, timeout time.Duration, out io.Writer) (*link, error) {
	d := net.Dialer{Timeout: timeout}
	t0 := time.Now()
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	raw.SetDeadline(time.Now().Add(timeout))
	conn, err := proto.ClientHandshake(raw, psk, rand.Reader)
	if err != nil {
		raw.Close()
		return nil, err
	}
	fmt.Fprintf(out, "connected to %s, handshake done in %s\n", addr, ms(time.Since(t0)))
	return &link{raw: raw, conn: conn, timeout: timeout, out: out, start: time.Now()}, nil
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond)) }

func (l *link) send(ch uint8, msgs ...proto.Payload) error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	var buf []byte
	var err error
	for _, m := range msgs {
		if buf, err = proto.Append(buf, ch, m); err != nil {
			return err
		}
	}
	l.raw.SetWriteDeadline(deadline(l.timeout))
	return l.conn.WriteFrame(buf)
}

func deadline(d time.Duration) time.Time {
	if d <= 0 {
		return time.Time{}
	}
	return time.Now().Add(d)
}

// next returns the next message from the hub. An error NOTIFY becomes an error.
func (l *link) next() (uint8, proto.Payload, error) {
	ch, p, _, err := l.nextSized()
	if err != nil {
		return 0, nil, err
	}
	if n, ok := p.(proto.Notify); ok && n.Level == proto.LevelErr {
		return ch, nil, fmt.Errorf("hub: %s", n.Text)
	}
	return ch, p, nil
}

// nextSized returns the next message and, for the first message of a frame,
// the frame's size on the wire (0 for the others).
func (l *link) nextSized() (uint8, proto.Payload, int, error) {
	for len(l.pending) == 0 {
		l.raw.SetReadDeadline(deadline(l.timeout))
		plain, err := l.conn.ReadFrame()
		if err != nil {
			return 0, nil, 0, err
		}
		l.size = 2 + len(plain) + proto.TagSize
		// Parse aliases the frame buffer, which the next ReadFrame reuses.
		if l.pending, err = proto.Parse(append([]byte(nil), plain...)); err != nil {
			return 0, nil, 0, err
		}
	}
	m := l.pending[0]
	l.pending = l.pending[1:]
	size := l.size
	l.size = 0
	p, err := proto.Decode(m.Type, m.Payload)
	if err != nil {
		return 0, nil, 0, err
	}
	return m.Chan, p, size, nil
}

type rttStats struct{ min, avg, max time.Duration }

// pings measures n round trips and prints a summary.
func (l *link) pings(ctx context.Context, n int, interval time.Duration, verbose bool) (rttStats, error) {
	var st rttStats
	var sum time.Duration
	for i := 1; i <= n; i++ {
		stamp := uint32(time.Since(l.start).Milliseconds())
		t0 := time.Now()
		if err := l.send(0, proto.Ping{T: stamp}); err != nil {
			return st, err
		}
		for {
			_, p, err := l.next()
			if err != nil {
				return st, err
			}
			if pong, ok := p.(proto.Pong); ok && pong.T == stamp {
				break
			}
		}
		rtt := time.Since(t0)
		if verbose {
			fmt.Fprintf(l.out, "pong %d: rtt=%s\n", i, ms(rtt))
		}
		sum += rtt
		if i == 1 || rtt < st.min {
			st.min = rtt
		}
		st.max = max(st.max, rtt)
		if i < n {
			select {
			case <-ctx.Done():
				return st, ctx.Err()
			case <-time.After(interval):
			}
		}
	}
	if n > 0 {
		st.avg = sum / time.Duration(n)
	}
	f := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	fmt.Fprintf(l.out, "rtt min/avg/max = %.1f/%.1f/%.1f ms (%d pings)\n", f(st.min), f(st.avg), f(st.max), n)
	return st, nil
}

// bench asks the hub to stream total bytes and reports RTT and throughput.
func (l *link) bench(ctx context.Context, total uint32, chunk uint16) error {
	if _, err := l.pings(ctx, 5, 50*time.Millisecond, false); err != nil {
		return err
	}
	const ch = 1
	t0 := time.Now()
	if err := l.send(ch, proto.Open{Kind: proto.KindBench}, proto.BenchReq{Bytes: total, Chunk: chunk}); err != nil {
		return err
	}
	var got, chunks int
	var first time.Duration
	for done := false; !done; {
		_, p, err := l.next()
		if err != nil {
			return err
		}
		switch m := p.(type) {
		case proto.BenchData:
			if chunks == 0 {
				first = time.Since(t0)
			}
			got += len(m.Data)
			chunks++
		case proto.BenchDone:
			done = true
		}
	}
	elapsed := time.Since(t0)
	if got != int(total) {
		return fmt.Errorf("bench: received %d bytes, asked for %d", got, total)
	}
	fmt.Fprintf(l.out, "received %d bytes in %d chunks of up to %d\n", got, chunks, chunk)
	fmt.Fprintf(l.out, "first byte after %s, total %s\n", ms(first), ms(elapsed))
	fmt.Fprintf(l.out, "throughput = %.1f KB/s (payload; %d bytes of framing and tags per chunk not counted)\n",
		float64(got)/1024/elapsed.Seconds(), 2+proto.TagSize+4)
	return l.send(ch, proto.Close{})
}
