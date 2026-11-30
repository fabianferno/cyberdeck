package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

func startBenchHub(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { serve(ctx, ln, io.Discard); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ln.Addr().String()
}

// plainClient speaks the unencrypted bench framing: len u16 | packed messages.
type plainClient struct {
	t *testing.T
	c net.Conn
}

func dialPlain(t *testing.T, addr string) *plainClient {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	return &plainClient{t, c}
}

func (p *plainClient) send(ch uint8, msgs ...proto.Payload) {
	p.t.Helper()
	var body []byte
	for _, m := range msgs {
		body, _ = proto.Append(body, ch, m)
	}
	frame := binary.LittleEndian.AppendUint16(nil, uint16(len(body)))
	if _, err := p.c.Write(append(frame, body...)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *plainClient) frame() []proto.Msg {
	p.t.Helper()
	var hdr [2]byte
	if _, err := io.ReadFull(p.c, hdr[:]); err != nil {
		p.t.Fatalf("read: %v", err)
	}
	body := make([]byte, binary.LittleEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(p.c, body); err != nil {
		p.t.Fatalf("read: %v", err)
	}
	msgs, err := proto.Parse(body)
	if err != nil {
		p.t.Fatal(err)
	}
	return msgs
}

func TestPlainPingGetsPong(t *testing.T) {
	c := dialPlain(t, startBenchHub(t))
	c.send(0, proto.Ping{T: 77})
	msgs := c.frame()
	if len(msgs) != 1 || msgs[0].Type != proto.TypePong || binary.LittleEndian.Uint32(msgs[0].Payload) != 77 {
		t.Fatalf("got %+v, want one PONG{77}", msgs)
	}
}

func TestPlainBenchStreamsRequestedBytesThenDone(t *testing.T) {
	c := dialPlain(t, startBenchHub(t))
	c.send(1, proto.Open{Kind: proto.KindBench}, proto.BenchReq{Bytes: 5000, Chunk: 1400})
	total, done := 0, false
	for !done {
		for _, m := range c.frame() {
			switch m.Type {
			case proto.TypeBenchData:
				if len(m.Payload) > 1400 {
					t.Errorf("chunk of %d bytes, want at most 1400", len(m.Payload))
				}
				total += len(m.Payload)
			case proto.TypeBenchDone:
				done = true
			}
		}
	}
	if total != 5000 {
		t.Errorf("received %d bytes, want 5000", total)
	}
}

func TestPlainBenchRefusesOversizeRequests(t *testing.T) {
	c := dialPlain(t, startBenchHub(t))
	c.send(1, proto.Open{Kind: proto.KindBench}, proto.BenchReq{Bytes: maxBenchBytes + 1, Chunk: 1024})
	msgs := c.frame()
	if len(msgs) != 1 || msgs[0].Type != proto.TypeNotify {
		t.Fatalf("got %+v, want an error NOTIFY", msgs)
	}
}

func TestOnlyBenchMessagesAreServed(t *testing.T) {
	// The plaintext tool must never grow into a way to reach a shell or agents.
	c := dialPlain(t, startBenchHub(t))
	c.send(1, proto.Open{Kind: proto.KindTerm})
	msgs := c.frame()
	if len(msgs) != 1 || msgs[0].Type != proto.TypeNotify {
		t.Fatalf("OPEN TERM got %+v, want an error NOTIFY", msgs)
	}
	c.send(1, proto.InputLine{Text: "id"})
	c.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := c.c.Read(make([]byte, 16)); n != 0 || err != io.EOF {
		t.Fatalf("INPUT_LINE: read %d bytes, err %v; want the connection closed", n, err)
	}
}

// The PSP's C bench client (psp/src), built for the host, must complete a
// full bench against this server.
func TestCBenchClientCompletesAgainstBenchHub(t *testing.T) {
	out, err := runCClient(t, startBenchHub(t), "20000")
	if err != nil {
		t.Fatalf("C client failed: %v\n%s", err, out)
	}
	if !regexp.MustCompile(`(?m)^RTT ms  min \d+\.\d  avg \d+\.\d  max \d+\.\d  \(10 pings\)$`).MatchString(out) {
		t.Errorf("no RTT line:\n%s", out)
	}
	rows := regexp.MustCompile(`(?m)^ *(\d+) +20000 +(\d+) +\d+\.\d +\d+\.\d +\d+\.\d$`).FindAllStringSubmatch(out, -1)
	wantFrames := map[string]string{"128": "158", "256": "80", "512": "41", "1024": "21", "1400": "16", "2048": "11", "4096": "6"}
	if len(rows) != len(wantFrames) {
		t.Fatalf("%d result rows, want %d:\n%s", len(rows), len(wantFrames), out)
	}
	for _, r := range rows {
		// ceil(20000/chunk) data frames plus the BENCH_DONE frame
		if wantFrames[r[1]] != r[2] {
			t.Errorf("chunk %s: %s frames, want %s", r[1], r[2], wantFrames[r[1]])
		}
	}
}

func TestCBenchClientReportsHubRefusal(t *testing.T) {
	out, err := runCClient(t, startBenchHub(t), "999999999") // over maxBenchBytes
	if err == nil || !strings.Contains(out, "bench failed: hub: bench: request refused") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
}

func runCClient(t *testing.T, addr, bytes string) (string, error) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "host_bench")
	psp := "../../psp/"
	build := exec.Command(cc, "-std=c99", "-D_POSIX_C_SOURCE=200809L", "-D_DARWIN_C_SOURCE", "-O2", "-Wall", "-Wextra", "-Werror",
		"-I"+psp+"src", "-I"+psp+"src/monocypher", psp+"tests/host_bench.c", psp+"src/proto.c", psp+"src/bench.c",
		psp+"src/net_tcp.c", psp+"src/rng.c", psp+"src/monocypher/monocypher.c", "-o", bin)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the C client: %v\n%s", err, out)
	}
	host, port, _ := net.SplitHostPort(addr)
	out, err := exec.Command(bin, host, port, bytes).CombinedOutput()
	return string(out), err
}
