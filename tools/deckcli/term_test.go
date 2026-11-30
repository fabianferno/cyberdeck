package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/agents"
	"github.com/fabianferno/cyberdeck/hub/proto"
	"github.com/fabianferno/cyberdeck/hub/server"
)

func withStdin(t *testing.T, s string) {
	old := stdin
	stdin = strings.NewReader(s)
	t.Cleanup(func() { stdin = old })
}

func termHub(t *testing.T) (string, string) {
	return startHub(t, func(c *server.Config) {
		c.Shell = []string{"/bin/sh"}
		c.TermCols, c.TermRows = 60, 10
		c.TermFPS = 30
	})
}

func TestTermLineModePrintsFinalScreen(t *testing.T) {
	addr, keyFile := termHub(t)
	withStdin(t, "echo deck-$((6*7))\nprintf '\\342\\224\\214\\342\\224\\200\\342\\224\\220\\n'\n")
	out, err := deckcli(t, "-addr", addr, "-key", keyFile, "term", "-line", "-settle", "300ms")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "deck-42\n") {
		t.Errorf("no command output in the final screen:\n%s", out)
	}
	if !strings.Contains(out, "┌─┐") {
		t.Errorf("box-drawing characters did not survive the atlas round trip:\n%s", out)
	}
}

func TestTermLineModeStopsWhenShellExits(t *testing.T) {
	addr, keyFile := termHub(t)
	withStdin(t, "echo bye-$((1+1))\nexit\n")
	out, err := deckcli(t, "-addr", addr, "-key", keyFile, "term", "-line", "-settle", "2s")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "bye-2") {
		t.Errorf("final screen:\n%s", out)
	}
}

func TestTermInteractiveNeedsATerminal(t *testing.T) {
	addr, keyFile := termHub(t)
	withStdin(t, "")
	if _, err := deckcli(t, "-addr", addr, "-key", keyFile, "term"); err == nil ||
		!strings.Contains(err.Error(), "not a terminal") {
		t.Errorf("err = %v", err)
	}
}

func TestParseKeys(t *testing.T) {
	k := func(key, mods uint8) proto.InputKey { return proto.InputKey{Key: key, Mods: mods} }
	for in, want := range map[string][]proto.InputKey{
		"ls\r":         {k('l', 0), k('s', 0), k(proto.KeyEnter, 0)},
		"\x03":         {k('c', proto.ModCtrl)},
		"\x1b[A\x1bOB": {k(proto.KeyUp, 0), k(proto.KeyDown, 0)},
		"\x1b[5~":      {k(proto.KeyPageUp, 0)},
		"\x1b":         {k(proto.KeyEsc, 0)},
		"\x1bx":        {k('x', proto.ModAlt)},
		"\t\x7f":       {k(proto.KeyTab, 0), k(proto.KeyBackspace, 0)},
		"é":            nil,
	} {
		got, quit := parseKeys([]byte(in))
		if quit || !reflect.DeepEqual(got, want) {
			t.Errorf("parseKeys(%q) = %v, %v; want %v", in, got, quit, want)
		}
	}
	if keys, quit := parseKeys([]byte("a\x1db")); !quit || len(keys) != 1 {
		t.Errorf("Ctrl-] should quit after the keys before it: %v %v", keys, quit)
	}
}

func TestAgentsCommand(t *testing.T) {
	m := agents.NewManager(&agents.Demo{Start: 10 * time.Millisecond, Every: time.Hour, Tick: 50 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	addr, keyFile := startHub(t, func(c *server.Config) { c.Agents = m })
	time.Sleep(100 * time.Millisecond) // let the demo raise its approvals
	out, err := deckcli(t, "-addr", addr, "-key", keyFile, "agents", "-once")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "agent  4 scraper        FAIL") {
		t.Errorf("no agent list:\n%s", out)
	}
	out, err = deckcli(t, "-addr", addr, "-key", keyFile, "agents", "-deny", "2", "-note", "not now")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "approval #2 denied") {
		t.Errorf("no confirmation:\n%s", out)
	}
}
