package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/fabianferno/cyberdeck/hub/server"
)

var key = []byte(strings.Repeat("k", 32))

// startHub runs a real hub on loopback and returns its address and a key file.
func startHub(t *testing.T, mod func(*server.Config)) (addr, keyFile string) {
	t.Helper()
	cfg := server.Config{PSK: key, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if mod != nil {
		mod(&cfg)
	}
	srv, err := server.New(cfg)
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

	keyFile = filepath.Join(t.TempDir(), "deck.key")
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	return ln.Addr().String(), keyFile
}

func deckcli(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(context.Background(), args, &out)
	return out.String(), err
}

func TestPingReportsOneRTTPerPingAndASummary(t *testing.T) {
	addr, keyFile := startHub(t, nil)
	out, err := deckcli(t, "-addr", addr, "-key", keyFile, "ping", "-n", "3", "-interval", "1ms")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := len(regexp.MustCompile(`(?m)^pong \d+: rtt=`).FindAllString(out, -1)); n != 3 {
		t.Errorf("%d pong lines, want 3:\n%s", n, out)
	}
	if !regexp.MustCompile(`(?m)^rtt min/avg/max = [\d.]+/[\d.]+/[\d.]+ ms`).MatchString(out) {
		t.Errorf("no RTT summary:\n%s", out)
	}
}

func TestBenchReportsBytesReceivedAndThroughput(t *testing.T) {
	addr, keyFile := startHub(t, nil)
	out, err := deckcli(t, "-addr", addr, "-key", keyFile, "bench", "-bytes", "100000", "-chunk", "1000")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "received 100000 bytes in 100 chunks") {
		t.Errorf("byte/chunk count missing:\n%s", out)
	}
	if !regexp.MustCompile(`throughput = [\d.]+ KB/s`).MatchString(out) {
		t.Errorf("no throughput line:\n%s", out)
	}
	if !regexp.MustCompile(`rtt min/avg/max = `).MatchString(out) {
		t.Errorf("no RTT line:\n%s", out)
	}
}

func TestBenchSurfacesHubRefusal(t *testing.T) {
	addr, keyFile := startHub(t, func(c *server.Config) { c.MaxBenchBytes = 1000 })
	out, err := deckcli(t, "-addr", addr, "-key", keyFile, "bench", "-bytes", "5000", "-chunk", "100")
	if err == nil || !strings.Contains(err.Error(), "outside limits") {
		t.Errorf("err = %v, want the hub's refusal\n%s", err, out)
	}
}

func TestWrongKeyFailsWithoutDetails(t *testing.T) {
	addr, _ := startHub(t, nil)
	other := filepath.Join(t.TempDir(), "other.key")
	os.WriteFile(other, []byte(strings.Repeat("x", 32)), 0o600)
	_, err := deckcli(t, "-addr", addr, "-key", other, "ping")
	if err == nil || !strings.Contains(err.Error(), "handshake failed") {
		t.Errorf("err = %v, want handshake failure", err)
	}
}

func TestBadKeyFileAndUnknownCommandAreErrors(t *testing.T) {
	addr, keyFile := startHub(t, nil)
	short := filepath.Join(t.TempDir(), "short.key")
	os.WriteFile(short, []byte("short"), 0o600)
	if _, err := deckcli(t, "-addr", addr, "-key", short, "ping"); err == nil {
		t.Error("5-byte key accepted")
	}
	if _, err := deckcli(t, "-addr", addr, "-key", keyFile, "dance"); err == nil {
		t.Error("unknown command accepted")
	}
	if _, err := deckcli(t, "-addr", addr, "-key", keyFile); err == nil {
		t.Error("missing command accepted")
	}
}
