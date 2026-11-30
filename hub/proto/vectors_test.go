package proto

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/curve25519"
)

// The files in test-vectors/ are the contract between this package and
// psp/src/proto.c. Regenerate them with:
//
//	go test ./hub/proto -run TestVectors -update
//
// and commit the result together with docs/PROTOCOL.md.
var update = flag.Bool("update", false, "rewrite test-vectors/ from the Go implementation")

const vectorDir = "../../test-vectors"

type handshakeVector struct {
	PSK         string `json:"psk"`
	ECPriv      string `json:"e_c_priv"`
	ECPub       string `json:"e_c_pub"`
	ESPriv      string `json:"e_s_priv"`
	ESPub       string `json:"e_s_pub"`
	NonceC      string `json:"nonce_c"`
	NonceS      string `json:"nonce_s"`
	DH          string `json:"dh"`
	KC2S        string `json:"k_c2s"`
	KS2C        string `json:"k_s2c"`
	ConfirmS    string `json:"confirm_s"`
	ConfirmC    string `json:"confirm_c"`
	Hello       string `json:"hello"`
	Welcome     string `json:"welcome"`
	Confirm     string `json:"confirm"`
	FirstC2S    string `json:"first_c2s_frame"`
	FirstC2SMsg string `json:"first_c2s_plaintext"`
	FirstS2C    string `json:"first_s2c_frame"`
	FirstS2CMsg string `json:"first_s2c_plaintext"`
}

type frameVector struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	Counter   uint64 `json:"counter"`
	Plaintext string `json:"plaintext"`
	Frame     string `json:"frame"`
}

type messageVector struct {
	Name    string `json:"name"`
	Type    uint8  `json:"type"`
	Chan    uint8  `json:"chan"`
	Payload string `json:"payload"`
	Packed  string `json:"packed"`
}

type diffVector struct {
	Name   string `json:"name"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Base   string `json:"base_cells"`
	Runs   string `json:"runs"`
	Result string `json:"result_cells"`
}

func cellsHex(cells []Cell) string {
	b := make([]byte, 0, len(cells)*2)
	for _, c := range cells {
		b = append(b, c.Ch, c.Attr)
	}
	return hex.EncodeToString(b)
}

func buildHandshakeVector(t *testing.T) handshakeVector {
	psk := seq(0, 32)
	ecPriv, esPriv := unhex(t, rfcAlicePriv), unhex(t, rfcBobPriv)
	nonceC, nonceS := seq(0xa0, 16), seq(0xc0, 16)
	ecPub, _ := curve25519.X25519(ecPriv, curve25519.Basepoint)
	esPub, _ := curve25519.X25519(esPriv, curve25519.Basepoint)
	dh, err := curve25519.X25519(ecPriv, esPub)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := DeriveKeys(psk, dh, ecPub, esPub, nonceC, nonceS)
	if err != nil {
		t.Fatal(err)
	}
	cs, cc := keys.ConfirmS(), keys.ConfirmC()
	hello := append(append([]byte{'D', 'K', Version}, ecPub...), nonceC...)
	welcome := append(append(append([]byte{}, esPub...), nonceS...), cs[:]...)

	ping, _ := Append(nil, 0, Ping{T: 1000})
	pong, _ := Append(nil, 0, Pong{T: 1000})
	c2s, _ := SealFrame(nil, &keys.C2S, 0, ping)
	s2c, _ := SealFrame(nil, &keys.S2C, 0, pong)
	h := hex.EncodeToString
	return handshakeVector{
		PSK: h(psk), ECPriv: h(ecPriv), ECPub: h(ecPub), ESPriv: h(esPriv), ESPub: h(esPub),
		NonceC: h(nonceC), NonceS: h(nonceS), DH: h(dh),
		KC2S: h(keys.C2S[:]), KS2C: h(keys.S2C[:]), ConfirmS: h(cs[:]), ConfirmC: h(cc[:]),
		Hello: h(hello), Welcome: h(welcome), Confirm: h(cc[:]),
		FirstC2S: h(c2s), FirstC2SMsg: h(ping), FirstS2C: h(s2c), FirstS2CMsg: h(pong),
	}
}

func buildFrameVectors(t *testing.T) []frameVector {
	var key [KeySize]byte
	copy(key[:], seq(0x10, 32))
	cases := []struct {
		name    string
		counter uint64
		plain   []byte
	}{
		{"empty plaintext, counter 0", 0, nil},
		{"short, counter 1", 1, []byte("hello")},
		{"64 bytes (one ChaCha block), counter 2", 2, seq(0, 64)},
		{"300 bytes, counter 255", 255, bytes.Repeat(seq(0, 100), 3)},
		{"counter above 32 bits", 1<<32 + 5, []byte("counter is 64-bit little-endian")},
	}
	var out []frameVector
	for _, c := range cases {
		frame, err := SealFrame(nil, &key, c.counter, c.plain)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, frameVector{c.name, hex.EncodeToString(key[:]), c.counter,
			hex.EncodeToString(c.plain), hex.EncodeToString(frame)})
	}
	return out
}

func buildMessageVectors(t *testing.T) []messageVector {
	var out []messageVector
	for i, c := range msgCases {
		ch := uint8(i % 4)
		packed, err := Append(nil, ch, c.msg)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, messageVector{c.name, c.typ, ch, c.hex, hex.EncodeToString(packed)})
	}
	return out
}

func buildDiffVectors(t *testing.T) []diffVector {
	const cols, rows = 12, 4
	text := func(g []Cell, row, col int, s string, attr uint8) {
		for i := 0; i < len(s); i++ {
			g[row*cols+col+i] = Cell{s[i], attr}
		}
	}
	prompt := blank(cols, rows)
	text(prompt, 0, 0, "$ ls", 0x01)
	listing := append([]Cell(nil), prompt...)
	text(listing, 1, 0, "hub  psp", 0x04)
	text(listing, 2, 0, "$", 0x01)
	ruled := append([]Cell(nil), listing...)
	text(ruled, 3, 0, strings.Repeat("\x92", cols), 0x09)

	steps := []struct {
		name       string
		base, next []Cell
	}{
		{"no change", prompt, prompt},
		{"literal runs on two rows", prompt, listing},
		{"full-width RLE run", listing, ruled},
		{"clear screen", ruled, blank(cols, rows)},
	}
	var out []diffVector
	for _, s := range steps {
		runs := AppendDiffRuns(nil, s.base, s.next, cols, rows)
		out = append(out, diffVector{s.name, cols, rows, cellsHex(s.base), hex.EncodeToString(runs), cellsHex(s.next)})
	}
	return out
}

func cArray(b *strings.Builder, name string, data []byte) {
	fmt.Fprintf(b, "static const uint8_t %s[%d] = {", name, max(len(data), 1))
	for i, v := range data {
		if i%16 == 0 {
			b.WriteString("\n   ")
		}
		fmt.Fprintf(b, " 0x%02x,", v)
	}
	if len(data) == 0 {
		b.WriteString(" 0 /* empty */")
	}
	b.WriteString("\n};\n")
}

// buildCHeader renders the crypto vectors as C arrays: the PSP must not parse JSON.
func buildCHeader(t *testing.T, hs handshakeVector, frames []frameVector, msgs []messageVector, diffs []diffVector) []byte {
	var b strings.Builder
	b.WriteString("/* GENERATED by `go test ./hub/proto -run TestVectors -update`. DO NOT EDIT.\n")
	b.WriteString(" * Same data as handshake.json, frames.json, messages.json and diffs.json. */\n")
	b.WriteString("#ifndef DECK_VECTORS_H\n#define DECK_VECTORS_H\n\n#include <stddef.h>\n#include <stdint.h>\n\n")
	for _, f := range []struct{ name, val string }{
		{"HS_PSK", hs.PSK}, {"HS_EC_PRIV", hs.ECPriv}, {"HS_EC_PUB", hs.ECPub},
		{"HS_ES_PRIV", hs.ESPriv}, {"HS_ES_PUB", hs.ESPub},
		{"HS_NONCE_C", hs.NonceC}, {"HS_NONCE_S", hs.NonceS}, {"HS_DH", hs.DH},
		{"HS_K_C2S", hs.KC2S}, {"HS_K_S2C", hs.KS2C},
		{"HS_CONFIRM_S", hs.ConfirmS}, {"HS_CONFIRM_C", hs.ConfirmC},
		{"HS_HELLO", hs.Hello}, {"HS_WELCOME", hs.Welcome}, {"HS_CONFIRM", hs.Confirm},
		{"HS_FIRST_C2S_PLAIN", hs.FirstC2SMsg}, {"HS_FIRST_C2S_FRAME", hs.FirstC2S},
		{"HS_FIRST_S2C_PLAIN", hs.FirstS2CMsg}, {"HS_FIRST_S2C_FRAME", hs.FirstS2C},
	} {
		cArray(&b, f.name, unhex(t, f.val))
	}
	b.WriteString("\nstruct frame_vec {\n    const char *name;\n    const uint8_t *key;\n    uint64_t counter;\n")
	b.WriteString("    const uint8_t *plain;\n    size_t plain_len;\n    const uint8_t *frame;\n    size_t frame_len;\n};\n\n")
	for i, f := range frames {
		cArray(&b, fmt.Sprintf("FRAME%d_KEY", i), unhex(t, f.Key))
		cArray(&b, fmt.Sprintf("FRAME%d_PLAIN", i), unhex(t, f.Plaintext))
		cArray(&b, fmt.Sprintf("FRAME%d_WIRE", i), unhex(t, f.Frame))
	}
	fmt.Fprintf(&b, "\nstatic const struct frame_vec FRAME_VECS[%d] = {\n", len(frames))
	for i, f := range frames {
		fmt.Fprintf(&b, "    {%q, FRAME%d_KEY, UINT64_C(%d), FRAME%d_PLAIN, %d, FRAME%d_WIRE, %d},\n",
			f.Name, i, f.Counter, i, len(f.Plaintext)/2, i, len(f.Frame)/2)
	}
	b.WriteString("};\n")

	b.WriteString("\nstruct msg_vec {\n    const char *name;\n    uint8_t type;\n    uint8_t chan;\n")
	b.WriteString("    const uint8_t *payload;\n    size_t payload_len;\n    const uint8_t *packed;\n    size_t packed_len;\n};\n\n")
	for i, m := range msgs {
		cArray(&b, fmt.Sprintf("MSG%d_PAYLOAD", i), unhex(t, m.Payload))
		cArray(&b, fmt.Sprintf("MSG%d_PACKED", i), unhex(t, m.Packed))
	}
	fmt.Fprintf(&b, "\nstatic const struct msg_vec MSG_VECS[%d] = {\n", len(msgs))
	for i, m := range msgs {
		fmt.Fprintf(&b, "    {%q, 0x%02x, %d, MSG%d_PAYLOAD, %d, MSG%d_PACKED, %d},\n",
			m.Name, m.Type, m.Chan, i, len(m.Payload)/2, i, len(m.Packed)/2)
	}
	b.WriteString("};\n")

	b.WriteString("\nstruct diff_vec {\n    const char *name;\n    int cols, rows;\n    const uint8_t *base;\n")
	b.WriteString("    const uint8_t *runs;\n    size_t runs_len;\n    const uint8_t *result; /* cells: ch, attr */\n};\n\n")
	for i, d := range diffs {
		cArray(&b, fmt.Sprintf("DIFF%d_BASE", i), unhex(t, d.Base))
		cArray(&b, fmt.Sprintf("DIFF%d_RUNS", i), unhex(t, d.Runs))
		cArray(&b, fmt.Sprintf("DIFF%d_RESULT", i), unhex(t, d.Result))
	}
	fmt.Fprintf(&b, "\nstatic const struct diff_vec DIFF_VECS[%d] = {\n", len(diffs))
	for i, d := range diffs {
		fmt.Fprintf(&b, "    {%q, %d, %d, DIFF%d_BASE, DIFF%d_RUNS, %d, DIFF%d_RESULT},\n",
			d.Name, d.Cols, d.Rows, i, i, len(d.Runs)/2, i)
	}
	b.WriteString("};\n\n#endif\n")
	return []byte(b.String())
}

func TestVectors(t *testing.T) {
	hs := buildHandshakeVector(t)
	frames := buildFrameVectors(t)
	msgs := buildMessageVectors(t)
	diffs := buildDiffVectors(t)
	files := map[string][]byte{"vectors.h": buildCHeader(t, hs, frames, msgs, diffs)}
	for name, v := range map[string]any{
		"handshake.json": hs,
		"frames.json":    frames,
		"messages.json":  msgs,
		"diffs.json":     diffs,
	} {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		files[name] = append(data, '\n')
	}
	for name, want := range files {
		path := filepath.Join(vectorDir, name)
		if *update {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v (run with -update to generate)", name, err)
		} else if !bytes.Equal(got, want) {
			t.Errorf("%s no longer matches the Go implementation: the wire format changed. "+
				"If that is intended, rerun with -update and update docs/PROTOCOL.md and psp/src/proto.c.", name)
		}
	}
}

// The committed handshake vector must agree with the values derived
// independently of this package in handshake_test.go.
func TestHandshakeVectorMatchesIndependentValues(t *testing.T) {
	hs := buildHandshakeVector(t)
	for name, pair := range map[string][2]string{
		"e_c_pub":   {hs.ECPub, rfcAlicePub},
		"e_s_pub":   {hs.ESPub, rfcBobPub},
		"dh":        {hs.DH, rfcShared},
		"k_c2s":     {hs.KC2S, wantC2S},
		"k_s2c":     {hs.KS2C, wantS2C},
		"confirm_s": {hs.ConfirmS, wantConfirmS},
		"confirm_c": {hs.ConfirmC, wantConfirmC},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %s, want %s", name, pair[0], pair[1])
		}
	}
}
