// Package proto implements the psp-deck wire protocol (docs/PROTOCOL.md):
// handshake, encrypted framing and message codecs. psp/src/proto.c must stay
// byte-for-byte compatible with it; test-vectors/ is the shared contract.
package proto

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/curve25519"
)

const (
	Version = 0

	PSKSize     = 32
	KeySize     = 32
	PubKeySize  = 32
	NonceSize   = 16
	ConfirmSize = 16

	HelloSize   = 2 + 1 + PubKeySize + NonceSize // magic | ver | e_c | nonce_c
	WelcomeSize = PubKeySize + NonceSize + ConfirmSize
)

// ErrHandshake is the only error a failed handshake reports. It deliberately
// does not say whether the magic, version, key or PSK was wrong.
var ErrHandshake = errors.New("proto: handshake failed")

// SessionKeys are the per-direction AEAD keys derived by the handshake.
type SessionKeys struct {
	C2S [KeySize]byte
	S2C [KeySize]byte
}

// DeriveKeys computes okm = BLAKE2b-512(key=PSK, dh || e_c || e_s || nonce_c || nonce_s)
// and splits it into k_c2s = okm[0:32], k_s2c = okm[32:64].
func DeriveKeys(psk, dh, eC, eS, nonceC, nonceS []byte) (SessionKeys, error) {
	var k SessionKeys
	if len(psk) != PSKSize || len(dh) != 32 || len(eC) != PubKeySize || len(eS) != PubKeySize ||
		len(nonceC) != NonceSize || len(nonceS) != NonceSize {
		return k, fmt.Errorf("proto: bad key-derivation input size")
	}
	h, err := blake2b.New512(psk)
	if err != nil {
		return k, err
	}
	for _, part := range [][]byte{dh, eC, eS, nonceC, nonceS} {
		h.Write(part)
	}
	okm := h.Sum(nil)
	copy(k.C2S[:], okm[:32])
	copy(k.S2C[:], okm[32:])
	return k, nil
}

func confirm(key []byte, label string) (out [ConfirmSize]byte) {
	h, err := blake2b.New(ConfirmSize, key)
	if err != nil {
		panic(err) // only possible with a bad size/key length, both fixed here
	}
	h.Write([]byte(label))
	copy(out[:], h.Sum(nil))
	return out
}

// ConfirmS is the server's key-confirmation value, BLAKE2b-128(key=k_s2c, "srv-confirm").
func (k SessionKeys) ConfirmS() [ConfirmSize]byte { return confirm(k.S2C[:], "srv-confirm") }

// ConfirmC is the client's key-confirmation value, BLAKE2b-128(key=k_c2s, "cli-confirm").
func (k SessionKeys) ConfirmC() [ConfirmSize]byte { return confirm(k.C2S[:], "cli-confirm") }

// ephemeral reads a private key then a nonce from rand, in that order.
func ephemeral(rand io.Reader) (priv, pub, nonce []byte, err error) {
	buf := make([]byte, 32+NonceSize)
	if _, err = io.ReadFull(rand, buf); err != nil {
		return nil, nil, nil, err
	}
	priv, nonce = buf[:32], buf[32:]
	pub, err = curve25519.X25519(priv, curve25519.Basepoint)
	return priv, pub, nonce, err
}

// ClientHandshake runs the PSP side of the handshake. rand supplies the
// ephemeral key and nonce (crypto/rand.Reader outside tests).
func ClientHandshake(rw io.ReadWriter, psk []byte, rand io.Reader) (*Conn, error) {
	priv, pub, nonceC, err := ephemeral(rand)
	if err != nil {
		return nil, err
	}
	hello := make([]byte, 0, HelloSize)
	hello = append(hello, 'D', 'K', Version)
	hello = append(hello, pub...)
	hello = append(hello, nonceC...)
	if _, err := rw.Write(hello); err != nil {
		return nil, err
	}

	var welcome [WelcomeSize]byte
	if _, err := io.ReadFull(rw, welcome[:]); err != nil {
		return nil, ErrHandshake
	}
	eS, nonceS, confirmS := welcome[:32], welcome[32:48], welcome[48:]
	dh, err := curve25519.X25519(priv, eS) // errors on an all-zero result
	if err != nil {
		return nil, ErrHandshake
	}
	keys, err := DeriveKeys(psk, dh, pub, eS, nonceC, nonceS)
	if err != nil {
		return nil, err
	}
	want := keys.ConfirmS()
	if subtle.ConstantTimeCompare(confirmS, want[:]) != 1 {
		return nil, ErrHandshake
	}
	cc := keys.ConfirmC()
	if _, err := rw.Write(cc[:]); err != nil {
		return nil, err
	}
	return NewConn(rw, keys, false)
}

// ServerHandshake runs the hub side of the handshake. The caller owns
// deadlines and rate limiting, and must close the connection on any error.
func ServerHandshake(rw io.ReadWriter, psk []byte, rand io.Reader) (*Conn, error) {
	var hello [HelloSize]byte
	if _, err := io.ReadFull(rw, hello[:]); err != nil {
		return nil, ErrHandshake
	}
	if hello[0] != 'D' || hello[1] != 'K' || hello[2] != Version {
		return nil, ErrHandshake
	}
	eC, nonceC := hello[3:35], hello[35:]

	priv, pub, nonceS, err := ephemeral(rand)
	if err != nil {
		return nil, err
	}
	dh, err := curve25519.X25519(priv, eC) // errors on an all-zero result
	if err != nil {
		return nil, ErrHandshake
	}
	keys, err := DeriveKeys(psk, dh, eC, pub, nonceC, nonceS)
	if err != nil {
		return nil, err
	}
	cs := keys.ConfirmS()
	welcome := make([]byte, 0, WelcomeSize)
	welcome = append(welcome, pub...)
	welcome = append(welcome, nonceS...)
	welcome = append(welcome, cs[:]...)
	if _, err := rw.Write(welcome); err != nil {
		return nil, ErrHandshake
	}

	var got [ConfirmSize]byte
	if _, err := io.ReadFull(rw, got[:]); err != nil {
		return nil, ErrHandshake
	}
	want := keys.ConfirmC()
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		return nil, ErrHandshake
	}
	return NewConn(rw, keys, true)
}
