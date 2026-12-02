package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/fabianferno/cyberdeck/hub/proto"
	"github.com/fabianferno/cyberdeck/hub/server"
)

const defaultListen = ":7878"

// duration lets TOML hold values like "15s".
type duration time.Duration

func (d *duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	if v < 0 {
		return fmt.Errorf("negative duration %q", text)
	}
	*d = duration(v)
	return nil
}

// fileConfig mirrors hub.toml. Omitted settings take the server defaults.
type fileConfig struct {
	Listen           string   `toml:"listen"`
	PSKFile          string   `toml:"psk_file"`
	HandshakeTimeout duration `toml:"handshake_timeout"`
	IdleTimeout      duration `toml:"idle_timeout"`
	WriteTimeout     duration `toml:"write_timeout"`
	HandshakeBurst   int      `toml:"handshake_burst"`
	HandshakeWindow  duration `toml:"handshake_window"`
	MaxBenchBytes    uint32   `toml:"max_bench_bytes"`
	Shell            []string `toml:"shell"`
	TermRows         int      `toml:"term_rows"`
	TermFPS          int      `toml:"term_fps"`
	SessionTTL       duration `toml:"session_ttl"`
	AuditLog         string   `toml:"audit_log"`
	DemoAgents       bool     `toml:"demo_agents"`
	Macros           []struct {
		Label string `toml:"label"`
		Text  string `toml:"text"`
	} `toml:"macro"`
}

type config struct {
	Listen     string
	AuditLog   string // path, resolved
	DemoAgents bool
	Server     server.Config
}

// loadConfig reads hub.toml. psk_file is resolved relative to the config file.
func loadConfig(path string) (config, error) {
	var fc fileConfig
	md, err := toml.DecodeFile(path, &fc)
	if err != nil {
		return config{}, err
	}
	if extra := md.Undecoded(); len(extra) > 0 {
		return config{}, fmt.Errorf("%s: unknown setting %q", path, extra[0].String())
	}
	if fc.PSKFile == "" {
		return config{}, fmt.Errorf("%s: psk_file is required", path)
	}
	rel := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(filepath.Dir(path), p)
	}
	psk, err := readKey(rel(fc.PSKFile))
	if err != nil {
		return config{}, err
	}
	if fc.Listen == "" {
		fc.Listen = defaultListen
	}
	if fc.AuditLog == "" {
		fc.AuditLog = "audit.log"
	}
	if len(fc.Macros) > proto.MaxMacros {
		return config{}, fmt.Errorf("%s: %d macros, at most %d", path, len(fc.Macros), proto.MaxMacros)
	}
	var macros []proto.Macro
	for i, m := range fc.Macros {
		if err := checkMacroField(m.Label, proto.MaxMacroLabel); err != nil {
			return config{}, fmt.Errorf("%s: macro %d label: %w", path, i+1, err)
		}
		if err := checkMacroField(m.Text, proto.MaxMacroText); err != nil {
			return config{}, fmt.Errorf("%s: macro %d text: %w", path, i+1, err)
		}
		macros = append(macros, proto.Macro{Label: m.Label, Text: m.Text})
	}
	return config{Listen: fc.Listen, AuditLog: rel(fc.AuditLog), DemoAgents: fc.DemoAgents, Server: server.Config{
		PSK:              psk,
		HandshakeTimeout: time.Duration(fc.HandshakeTimeout),
		IdleTimeout:      time.Duration(fc.IdleTimeout),
		WriteTimeout:     time.Duration(fc.WriteTimeout),
		HandshakeBurst:   fc.HandshakeBurst,
		HandshakeWindow:  time.Duration(fc.HandshakeWindow),
		MaxBenchBytes:    fc.MaxBenchBytes,
		Shell:            fc.Shell,
		TermRows:         fc.TermRows,
		TermFPS:          fc.TermFPS,
		SessionTTL:       time.Duration(fc.SessionTTL),
		Macros:           macros,
	}}, nil
}

// checkMacroField accepts 1..max bytes of printable ASCII: macros go into the
// PSP's line editor, which has no other characters.
func checkMacroField(s string, max int) error {
	if s == "" || len(s) > max {
		return fmt.Errorf("must be 1 to %d characters, found %d", max, len(s))
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return fmt.Errorf("%q: only printable ASCII is allowed", s)
		}
	}
	return nil
}

// readKey loads a pre-shared key file: exactly 32 raw bytes, the same file
// that is copied to the PSP as deck.key.
func readKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(key) != proto.PSKSize {
		return nil, fmt.Errorf("%s: key must be %d bytes, found %d", path, proto.PSKSize, len(key))
	}
	return key, nil
}

// genKey writes a new random key to path, refusing to replace an existing file.
func genKey(path string) error {
	key := make([]byte, proto.PSKSize)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
