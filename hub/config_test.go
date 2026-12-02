package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var key32 = strings.Repeat("k", 32)

func TestLoadConfigReadsSettingsAndKeyRelativeToConfigFile(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"deck.key": key32,
		"hub.toml": `
listen = "127.0.0.1:9000"
psk_file = "deck.key"
idle_timeout = "20s"
max_bench_bytes = 4096
`,
	})
	cfg, err := loadConfig(filepath.Join(dir, "hub.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9000" {
		t.Errorf("listen = %q", cfg.Listen)
	}
	if string(cfg.Server.PSK) != key32 {
		t.Errorf("PSK not loaded from psk_file")
	}
	if cfg.Server.IdleTimeout != 20*time.Second {
		t.Errorf("idle timeout = %v, want 20s", cfg.Server.IdleTimeout)
	}
	if cfg.Server.MaxBenchBytes != 4096 {
		t.Errorf("max bench bytes = %d, want 4096", cfg.Server.MaxBenchBytes)
	}
}

func TestLoadConfigDefaultsListenPort(t *testing.T) {
	dir := writeFiles(t, map[string]string{"deck.key": key32, "hub.toml": `psk_file = "deck.key"`})
	cfg, err := loadConfig(filepath.Join(dir, "hub.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":7878" {
		t.Errorf("listen = %q, want :7878", cfg.Listen)
	}
}

func TestLoadConfigRejectsBadInput(t *testing.T) {
	cases := map[string]map[string]string{
		"missing psk_file setting": {"hub.toml": `listen = ":1"`},
		"key file missing":         {"hub.toml": `psk_file = "nope.key"`},
		"key wrong size":           {"deck.key": "short", "hub.toml": `psk_file = "deck.key"`},
		"unknown setting (typo)":   {"deck.key": key32, "hub.toml": "psk_file = \"deck.key\"\nidle_timeout_secs = 5"},
		"bad duration":             {"deck.key": key32, "hub.toml": "psk_file = \"deck.key\"\nidle_timeout = \"soon\""},
		"negative duration":        {"deck.key": key32, "hub.toml": "psk_file = \"deck.key\"\nidle_timeout = \"-5s\""},
		"macro without text":       {"deck.key": key32, "hub.toml": macroToml("ls", "")},
		"macro label too long":     {"deck.key": key32, "hub.toml": macroToml(strings.Repeat("l", 17), "ls")},
		"macro text too long":      {"deck.key": key32, "hub.toml": macroToml("ls", strings.Repeat("x", 121))},
		"macro not ASCII":          {"deck.key": key32, "hub.toml": macroToml("ls", "echo \u00e9")},
		"macro control character":  {"deck.key": key32, "hub.toml": macroToml("ls", "ls\\nrm")},
		"13 macros":                {"deck.key": key32, "hub.toml": "psk_file = \"deck.key\"\n" + strings.Repeat("[[macro]]\nlabel = \"a\"\ntext = \"b\"\n", 13)},
	}
	for name, files := range cases {
		dir := writeFiles(t, files)
		if _, err := loadConfig(filepath.Join(dir, "hub.toml")); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGenKeyWritesPrivate32ByteKeyAndNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deck.key")
	if err := genKey(path); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil || len(first) != 32 {
		t.Fatalf("key is %d bytes (%v), want 32", len(first), err)
	}
	if bytes.Equal(first, make([]byte, 32)) {
		t.Error("key is all zeros")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("key mode = %v, want 0600", info.Mode().Perm())
	}
	if err := genKey(path); err == nil {
		t.Error("existing key was overwritten")
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(first, again) {
		t.Error("existing key changed")
	}
}

func TestLoadConfigTermAndAuditSettings(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"deck.key": key32,
		"hub.toml": `
psk_file = "deck.key"
shell = ["/bin/bash", "-l"]
term_rows = 20
term_fps = 5
session_ttl = "10m"
audit_log = "logs/audit.jsonl"
`,
	})
	cfg, err := loadConfig(filepath.Join(dir, "hub.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Server.Shell, " ") != "/bin/bash -l" || cfg.Server.TermRows != 20 || cfg.Server.TermFPS != 5 {
		t.Errorf("term settings = %v %d %d", cfg.Server.Shell, cfg.Server.TermRows, cfg.Server.TermFPS)
	}
	if cfg.Server.SessionTTL != 10*time.Minute {
		t.Errorf("session ttl = %v", cfg.Server.SessionTTL)
	}
	if cfg.AuditLog != filepath.Join(dir, "logs/audit.jsonl") {
		t.Errorf("audit log = %q, want it next to hub.toml", cfg.AuditLog)
	}
}

func TestLoadConfigDefaultsAuditLogNextToConfig(t *testing.T) {
	dir := writeFiles(t, map[string]string{"deck.key": key32, "hub.toml": `psk_file = "deck.key"`})
	cfg, err := loadConfig(filepath.Join(dir, "hub.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuditLog != filepath.Join(dir, "audit.log") {
		t.Errorf("audit log = %q", cfg.AuditLog)
	}
}

func macroToml(label, text string) string {
	return "psk_file = \"deck.key\"\n[[macro]]\nlabel = \"" + label + "\"\ntext = \"" + text + "\"\n"
}

func TestLoadConfigReadsMacros(t *testing.T) {
	dir := writeFiles(t, map[string]string{"deck.key": key32, "hub.toml": `
psk_file = "deck.key"

[[macro]]
label = "disk"
text = "df -h"

[[macro]]
label = "log"
text = "tail -n 20 audit.log"
`})
	cfg, err := loadConfig(filepath.Join(dir, "hub.toml"))
	if err != nil {
		t.Fatal(err)
	}
	m := cfg.Server.Macros
	if len(m) != 2 || m[0].Label != "disk" || m[0].Text != "df -h" || m[1].Text != "tail -n 20 audit.log" {
		t.Errorf("macros = %+v", m)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	example, err := os.ReadFile("hub.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	dir := writeFiles(t, map[string]string{"deck.key": key32, "hub.toml": string(example)})
	cfg, err := loadConfig(filepath.Join(dir, "hub.toml"))
	if err != nil {
		t.Fatalf("hub.example.toml: %v", err)
	}
	if !cfg.DemoAgents || len(cfg.Server.Macros) == 0 {
		t.Errorf("example: demo_agents %v, %d macros", cfg.DemoAgents, len(cfg.Server.Macros))
	}
}
