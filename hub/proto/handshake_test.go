package proto

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"testing"
)

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func seq(start byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = start + byte(i)
	}
	return b
}

// Fixed inputs: RFC 7748 §6.1 key pairs; expected outputs computed with
// Python hashlib.blake2b, independent of this package.
const (
	rfcAlicePriv = "77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a"
	rfcAlicePub  = "8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a"
	rfcBobPriv   = "5dab087e624a8a4b79e17f8b83800ee66f3bb1292618b6fd1c2f8b27ff88e0eb"
	rfcBobPub    = "de9edb7d7b7dc1b4d35b61c2ece435373f8343c85b78674dadfc7e146f882b4f"
	rfcShared    = "4a5d9d5ba4ce2de1728e3bf480350f25e07e21c947d19e3376f09b3c1e161742"

	wantC2S      = "f82121b436a19c11d7c4f1bd1b8ae78a98fcd24857a360b21eed7f83684b8c6b"
	wantS2C      = "a025d85d4bbfe8d66379b7fa0ae4cbe80dee8b099297a7026b05e6595480e7b6"
	wantConfirmS = "b14c565906e0c2b8cef9b7d111ac378a"
	wantConfirmC = "c8ed3a949f766125fda2d0d2e006dc02"
)

func TestDeriveKeysMatchesIndependentBlake2b(t *testing.T) {
	keys, err := DeriveKeys(seq(0, 32), unhex(t, rfcShared), unhex(t, rfcAlicePub), unhex(t, rfcBobPub),
		seq(0xa0, 16), seq(0xc0, 16))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(keys.C2S[:]); got != wantC2S {
		t.Errorf("k_c2s = %s, want %s", got, wantC2S)
	}
	if got := hex.EncodeToString(keys.S2C[:]); got != wantS2C {
		t.Errorf("k_s2c = %s, want %s", got, wantS2C)
	}
	cs, cc := keys.ConfirmS(), keys.ConfirmC()
	if got := hex.EncodeToString(cs[:]); got != wantConfirmS {
		t.Errorf("confirm_s = %s, want %s", got, wantConfirmS)
	}
	if got := hex.EncodeToString(cc[:]); got != wantConfirmC {
		t.Errorf("confirm_c = %s, want %s", got, wantConfirmC)
	}
}

func TestDeriveKeysRejectsWrongSizes(t *testing.T) {
	if _, err := DeriveKeys(seq(0, 31), seq(0, 32), seq(0, 32), seq(0, 32), seq(0, 16), seq(0, 16)); err == nil {
		t.Error("31-byte PSK accepted")
	}
	if _, err := DeriveKeys(seq(0, 32), seq(0, 32), seq(0, 32), seq(0, 32), seq(0, 15), seq(0, 16)); err == nil {
		t.Error("15-byte nonce accepted")
	}
}

// handshakeRand yields exactly priv || nonce, the order both sides read randomness in.
func handshakeRand(t testing.TB, privHex string, nonce []byte) io.Reader {
	return bytes.NewReader(append(unhex(t, privHex), nonce...))
}

// recorder captures every byte one side writes.
type recorder struct {
	net.Conn
	wrote bytes.Buffer
}

func (r *recorder) Write(p []byte) (int, error) {
	r.wrote.Write(p)
	return r.Conn.Write(p)
}

type hsResult struct {
	conn *Conn
	err  error
}

func runHandshake(t *testing.T, clientPSK, serverPSK []byte) (client, server hsResult, cw, sw []byte) {
	t.Helper()
	a, b := net.Pipe()
	cr, sr := &recorder{Conn: a}, &recorder{Conn: b}
	done := make(chan hsResult, 1)
	go func() {
		c, err := ServerHandshake(sr, serverPSK, handshakeRand(t, rfcBobPriv, seq(0xc0, 16)))
		if err != nil {
			b.Close()
		}
		done <- hsResult{c, err}
	}()
	c, err := ClientHandshake(cr, clientPSK, handshakeRand(t, rfcAlicePriv, seq(0xa0, 16)))
	if err != nil {
		a.Close()
	}
	server = <-done
	t.Cleanup(func() { a.Close(); b.Close() })
	return hsResult{c, err}, server, cr.wrote.Bytes(), sr.wrote.Bytes()
}

func TestHandshakeWireBytes(t *testing.T) {
	client, server, cw, sw := runHandshake(t, seq(0, 32), seq(0, 32))
	if client.err != nil || server.err != nil {
		t.Fatalf("handshake failed: client=%v server=%v", client.err, server.err)
	}
	// HELLO: "DK" | ver 0 | e_c | nonce_c, then CONFIRM: confirm_c
	wantClient := "444b00" + rfcAlicePub + hex.EncodeToString(seq(0xa0, 16)) + wantConfirmC
	if got := hex.EncodeToString(cw); got != wantClient {
		t.Errorf("client wrote\n %s\nwant\n %s", got, wantClient)
	}
	// WELCOME: e_s | nonce_s | confirm_s
	wantServer := rfcBobPub + hex.EncodeToString(seq(0xc0, 16)) + wantConfirmS
	if got := hex.EncodeToString(sw); got != wantServer {
		t.Errorf("server wrote\n %s\nwant\n %s", got, wantServer)
	}
}

func TestHandshakeThenFramesFlowBothWays(t *testing.T) {
	client, server, _, _ := runHandshake(t, seq(0, 32), seq(0, 32))
	if client.err != nil || server.err != nil {
		t.Fatalf("handshake failed: client=%v server=%v", client.err, server.err)
	}
	go func() {
		client.conn.WriteFrame([]byte("up 1"))
		client.conn.WriteFrame([]byte("up 2"))
	}()
	for _, want := range []string{"up 1", "up 2"} {
		got, err := server.conn.ReadFrame()
		if err != nil || string(got) != want {
			t.Fatalf("server read %q, %v; want %q", got, err, want)
		}
	}
	go server.conn.WriteFrame([]byte("down"))
	got, err := client.conn.ReadFrame()
	if err != nil || string(got) != "down" {
		t.Fatalf("client read %q, %v; want %q", got, err, "down")
	}
}

func TestHandshakeWrongPSKFailsBothSidesWithSameError(t *testing.T) {
	other := seq(1, 32)
	client, server, _, _ := runHandshake(t, other, seq(0, 32))
	if !errors.Is(client.err, ErrHandshake) {
		t.Errorf("client err = %v, want ErrHandshake", client.err)
	}
	if !errors.Is(server.err, ErrHandshake) {
		t.Errorf("server err = %v, want ErrHandshake", server.err)
	}
	if client.conn != nil || server.conn != nil {
		t.Error("a Conn was returned despite PSK mismatch")
	}
}

func TestServerRejectsBadMagicAndVersion(t *testing.T) {
	for name, hello := range map[string][]byte{
		"magic":   append([]byte{'X', 'K', 0}, seq(1, 48)...),
		"version": append([]byte{'D', 'K', 1}, seq(1, 48)...),
	} {
		t.Run(name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			go a.Write(hello)
			_, err := ServerHandshake(b, seq(0, 32), handshakeRand(t, rfcBobPriv, seq(0xc0, 16)))
			if !errors.Is(err, ErrHandshake) {
				t.Errorf("err = %v, want ErrHandshake", err)
			}
		})
	}
}

func TestServerRejectsLowOrderClientKey(t *testing.T) {
	// An all-zero public key forces an all-zero shared secret.
	hello := append([]byte{'D', 'K', 0}, make([]byte, 48)...)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go a.Write(hello)
	_, err := ServerHandshake(b, seq(0, 32), handshakeRand(t, rfcBobPriv, seq(0xc0, 16)))
	if !errors.Is(err, ErrHandshake) {
		t.Errorf("err = %v, want ErrHandshake", err)
	}
}
