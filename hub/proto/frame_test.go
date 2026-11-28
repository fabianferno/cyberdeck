package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func testKeys() SessionKeys {
	var k SessionKeys
	copy(k.C2S[:], seq(0x10, 32))
	copy(k.S2C[:], seq(0x50, 32))
	return k
}

// pair returns a client and server Conn joined by in-memory buffers.
func pair(t *testing.T) (client, server *Conn, c2s, s2c *bytes.Buffer) {
	t.Helper()
	c2s, s2c = &bytes.Buffer{}, &bytes.Buffer{}
	client, err := NewConn(readWriter{s2c, c2s}, testKeys(), false)
	if err != nil {
		t.Fatal(err)
	}
	server, err = NewConn(readWriter{c2s, s2c}, testKeys(), true)
	if err != nil {
		t.Fatal(err)
	}
	return client, server, c2s, s2c
}

type readWriter struct{ r, w *bytes.Buffer }

func (x readWriter) Read(p []byte) (int, error)  { return x.r.Read(p) }
func (x readWriter) Write(p []byte) (int, error) { return x.w.Write(p) }

func TestFrameLengthPrefixCountsCiphertextAndTag(t *testing.T) {
	client, _, c2s, _ := pair(t)
	if err := client.WriteFrame([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	wire := c2s.Bytes()
	if len(wire) != 2+5+16 {
		t.Fatalf("wire length = %d, want 23", len(wire))
	}
	if n := binary.LittleEndian.Uint16(wire); n != 5+16 {
		t.Errorf("len prefix = %d, want 21", n)
	}
	if bytes.Contains(wire, []byte("hello")) {
		t.Error("plaintext visible on the wire")
	}
}

func TestFramesRoundTripInOrder(t *testing.T) {
	client, server, _, _ := pair(t)
	msgs := []string{"one", "", "three"}
	for _, m := range msgs {
		if err := client.WriteFrame([]byte(m)); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range msgs {
		got, err := server.ReadFrame()
		if err != nil || string(got) != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
}

func TestSameplaintextEncryptsDifferentlyEachFrame(t *testing.T) {
	client, _, c2s, _ := pair(t)
	client.WriteFrame([]byte("same"))
	first := append([]byte(nil), c2s.Bytes()...)
	c2s.Reset()
	client.WriteFrame([]byte("same"))
	if bytes.Equal(first, c2s.Bytes()) {
		t.Error("two frames with the same plaintext are identical: nonce reused")
	}
}

func TestDirectionsUseDifferentKeys(t *testing.T) {
	client, server, c2s, s2c := pair(t)
	client.WriteFrame([]byte("same"))
	server.WriteFrame([]byte("same"))
	if bytes.Equal(c2s.Bytes(), s2c.Bytes()) {
		t.Error("client and server frames identical: directions share a key")
	}
}

func TestTamperedFrameIsRejectedAndConnStaysDead(t *testing.T) {
	client, server, c2s, _ := pair(t)
	client.WriteFrame([]byte("first"))
	c2s.Bytes()[4] ^= 0x01
	client.WriteFrame([]byte("second"))
	if _, err := server.ReadFrame(); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v, want ErrDecrypt", err)
	}
	if _, err := server.ReadFrame(); !errors.Is(err, ErrDecrypt) {
		t.Errorf("read after decrypt failure: err = %v, want ErrDecrypt", err)
	}
}

func TestReplayedFrameIsRejected(t *testing.T) {
	client, server, c2s, _ := pair(t)
	client.WriteFrame([]byte("pay"))
	frame := append([]byte(nil), c2s.Bytes()...)
	c2s.Write(frame) // attacker replays the same frame
	if _, err := server.ReadFrame(); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ReadFrame(); !errors.Is(err, ErrDecrypt) {
		t.Errorf("replayed frame: err = %v, want ErrDecrypt", err)
	}
}

func TestShortLengthPrefixIsRejected(t *testing.T) {
	_, server, c2s, _ := pair(t)
	c2s.Write([]byte{15, 0}) // shorter than a tag
	c2s.Write(make([]byte, 15))
	if _, err := server.ReadFrame(); !errors.Is(err, ErrDecrypt) {
		t.Errorf("err = %v, want ErrDecrypt", err)
	}
}

func TestOversizePlaintextIsRefused(t *testing.T) {
	client, _, c2s, _ := pair(t)
	if err := client.WriteFrame(make([]byte, MaxPlaintext)); err != nil {
		t.Errorf("MaxPlaintext rejected: %v", err)
	}
	c2s.Reset()
	if err := client.WriteFrame(make([]byte, MaxPlaintext+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
	if c2s.Len() != 0 {
		t.Error("bytes were written for an oversize frame")
	}
}

func TestCounterOverflowClosesInsteadOfWrapping(t *testing.T) {
	client, _, c2s, _ := pair(t)
	client.sendCtr = ^uint64(0)
	if err := client.WriteFrame([]byte("x")); !errors.Is(err, ErrCounter) {
		t.Errorf("err = %v, want ErrCounter", err)
	}
	if c2s.Len() != 0 {
		t.Error("frame sent with an exhausted counter")
	}
}

func TestNonceIsCounterLittleEndianThenZeros(t *testing.T) {
	got := frameNonce(0x0102030405060708)
	want := [24]byte{8, 7, 6, 5, 4, 3, 2, 1}
	if got != want {
		t.Errorf("nonce = %x, want %x", got, want)
	}
}
