package server

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/agents"
	"github.com/fabianferno/cyberdeck/hub/proto"
)

// buildCClient compiles the PSP's network client (psp/src: proto.c with
// Monocypher, bench.c, rng.c) for the host. The PSP runs the same C.
func buildCClient(t *testing.T) string {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "host_bench")
	psp := "../../psp/"
	build := exec.Command(cc, "-std=c99", "-D_POSIX_C_SOURCE=200809L", "-D_DARWIN_C_SOURCE", "-O2",
		"-Wall", "-Wextra", "-Werror", "-I"+psp+"src", "-I"+psp+"src/monocypher",
		psp+"tests/host_bench.c", psp+"src/proto.c", psp+"src/bench.c", psp+"src/net_tcp.c",
		psp+"src/rng.c", psp+"src/monocypher/monocypher.c", "-o", bin)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the C client: %v\n%s", err, out)
	}
	return bin
}

func runCClient(t *testing.T, bin, addr string, key []byte, bytes string) (string, error) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "deck.key")
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(addr)
	out, err := exec.Command(bin, "-k", keyFile, host, port, bytes).CombinedOutput()
	return string(out), err
}

// M4 host side: the C client completes the encrypted handshake with the real
// hub, then pings and runs the bench over the AEAD link.
func TestCClientEncryptedBenchAgainstHub(t *testing.T) {
	bin := buildCClient(t)
	out, err := runCClient(t, bin, startServer(t, nil), testPSK, "20000")
	if err != nil {
		t.Fatalf("C client failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "encrypted link up") {
		t.Errorf("no handshake line:\n%s", out)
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
		if wantFrames[r[1]] != r[2] {
			t.Errorf("chunk %s: %s frames, want %s", r[1], r[2], wantFrames[r[1]])
		}
	}
}

func TestCClientWrongKeyFailsHandshake(t *testing.T) {
	bin := buildCClient(t)
	bad := append([]byte(nil), testPSK...)
	bad[0] ^= 1
	out, err := runCClient(t, bin, startServer(t, nil), bad, "1000")
	if err == nil || !strings.Contains(out, "handshake failed") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
}

func TestCClientReportsHubRefusal(t *testing.T) {
	bin := buildCClient(t)
	addr := startServer(t, func(c *Config) { c.MaxBenchBytes = 1000 })
	out, err := runCClient(t, bin, addr, testPSK, "5000")
	if err == nil || !strings.Contains(out, "bench failed: hub: bench: request outside limits") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
}

// A peer that accepts but never answers (for example benchhub on the hub's
// port) must not hang the PSP: the handshake gives up after 5 s.
func TestCClientHandshakeTimesOut(t *testing.T) {
	bin := buildCClient(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(10 * time.Second)
		}
	}()
	start := time.Now()
	out, err := runCClient(t, bin, ln.Addr().String(), testPSK, "1000")
	if err == nil || !strings.Contains(out, "handshake failed") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
	if d := time.Since(start); d < 4*time.Second || d > 8*time.Second {
		t.Errorf("gave up after %s, want about 5s", d)
	}
}

// M6 PSP side: the C TERM client (keyboard, line editor, raw mode, screen
// apply + ACK) runs a shell on the real hub. Also writes a screenshot of the
// composed PSP screen to build/term.ppm for humans.
func TestCTermClientAgainstHub(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "host_term")
	psp := "../../psp/"
	srcs := []string{"tests/host_term.c", "src/termclient.c", "src/kbd.c", "src/lineedit.c", "src/screen.c",
		"src/ui.c", "src/render.c", "src/font.c", "src/proto.c", "src/net_tcp.c", "src/rng.c",
		"src/monocypher/monocypher.c"}
	args := []string{"-std=c99", "-D_POSIX_C_SOURCE=200809L", "-D_DARWIN_C_SOURCE", "-O2", "-Wall", "-Wextra",
		"-Werror", "-I" + psp + "src", "-I" + psp + "src/monocypher", "-o", bin}
	for _, s := range srcs {
		args = append(args, psp+s)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("building host_term: %v\n%s", err, out)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash (the test uses its TAB completion)")
	}
	addr := startServer(t, func(c *Config) {
		c.Shell = []string{bash, "--norc", "--noprofile"}
		c.TermFPS = 30
		c.Macros = []proto.Macro{{Label: "who", Text: "whoami"}, {Label: "answer", Text: "echo macro-$((40+2))"},
			{Label: "disk", Text: "df -h"}, {Label: "procs", Text: "ps aux | head"}, {Label: "logs", Text: "tail -n 20 audit.log"}}
	})
	keyFile := filepath.Join(t.TempDir(), "deck.key")
	os.WriteFile(keyFile, testPSK, 0o600)
	host, port, _ := net.SplitHostPort(addr)
	os.MkdirAll("../../build", 0o755)
	out, err := exec.Command(bin, "-k", keyFile, host, port, "../../build/term.ppm").CombinedOutput()
	if err != nil {
		t.Fatalf("host_term: %v\n%s", err, out)
	}
	for _, want := range []string{"term open: 60x26", `screen shows "PSP-42"`, "resumed the same shell after a reconnect", `screen shows "raw-5"`,
		`screen shows "/usr/bin"`, `screen shows "macro-42"`, "shell closed: shell exited", "new shell after exit"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in output:\n%s", want, out)
		}
	}
}

// Nothing listening: the PSP's connect must fail at once, not hang.
func TestCClientConnectRefusedFailsFast(t *testing.T) {
	bin := buildCClient(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	start := time.Now()
	out, err := runCClient(t, bin, addr, testPSK, "1000")
	if err == nil || !strings.Contains(out, "connect failed") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %s", d)
	}
}

// M7 PSP side: the C AGENTS tab against the hub's demo adapter. Writes
// build/agents.ppm and build/approval.ppm (what the PSP will show).
func TestCAgentsClientAgainstHub(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "host_agents")
	psp := "../../psp/"
	srcs := []string{"tests/host_agents.c", "src/agentsclient.c", "src/kbd.c", "src/lineedit.c", "src/screen.c",
		"src/ui.c", "src/render.c", "src/font.c", "src/proto.c", "src/net_tcp.c", "src/rng.c",
		"src/monocypher/monocypher.c"}
	args := []string{"-std=c99", "-D_POSIX_C_SOURCE=200809L", "-D_DARWIN_C_SOURCE", "-O2", "-Wall", "-Wextra",
		"-Werror", "-I" + psp + "src", "-I" + psp + "src/monocypher", "-o", bin}
	for _, s := range srcs {
		args = append(args, psp+s)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("building host_agents: %v\n%s", err, out)
	}
	m := agents.NewManager(&agents.Demo{Start: 50 * time.Millisecond, Every: 300 * time.Millisecond, Tick: 100 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	addr := startServer(t, func(c *Config) { c.Agents = m })
	keyFile := filepath.Join(t.TempDir(), "deck.key")
	os.WriteFile(keyFile, testPSK, 0o600)
	host, port, _ := net.SplitHostPort(addr)
	os.MkdirAll("../../build", 0o755)
	out, err := exec.Command(bin, "-k", keyFile, host, port, "../../build/agents.ppm", "../../build/approval.ppm").CombinedOutput()
	if err != nil {
		t.Fatalf("host_agents: %v\n%s", err, out)
	}
	for _, want := range []string{"agents: 5, approvals waiting: 2", "early release: nothing sent",
		"prod approval: approved after a 1 s hold, deploy release 1.4 live", "denied with note: ci branch cleanup skipped (later)",
		"command: scraper back up after restart", "snoozed: 1 left"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in output:\n%s", want, out)
		}
	}
}
