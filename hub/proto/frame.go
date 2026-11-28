package proto

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	TagSize = 16
	// MaxPlaintext is the largest frame plaintext: the u16 length prefix
	// counts ciphertext plus tag.
	MaxPlaintext = 0xFFFF - TagSize
)

var (
	// ErrDecrypt covers every way an incoming frame can be invalid. The
	// connection is unusable afterwards.
	ErrDecrypt = errors.New("proto: frame authentication failed")
	// ErrCounter means a direction ran out of nonces; the connection must close.
	ErrCounter = errors.New("proto: nonce counter exhausted")
	// ErrTooLarge means a plaintext does not fit in one frame.
	ErrTooLarge = errors.New("proto: frame too large")
)

// frameNonce is the implicit XChaCha20 nonce: counter u64 LE, then 16 zero bytes.
func frameNonce(counter uint64) (n [chacha20poly1305.NonceSizeX]byte) {
	binary.LittleEndian.PutUint64(n[:], counter)
	return n
}

// SealFrame appends one wire frame (len u16 | ciphertext | tag) to dst.
func SealFrame(dst []byte, key *[KeySize]byte, counter uint64, plain []byte) ([]byte, error) {
	if len(plain) > MaxPlaintext {
		return dst, ErrTooLarge
	}
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return dst, err
	}
	return sealFrame(dst, aead, counter, plain), nil
}

func sealFrame(dst []byte, aead cipher.AEAD, counter uint64, plain []byte) []byte {
	nonce := frameNonce(counter)
	dst = binary.LittleEndian.AppendUint16(dst, uint16(len(plain)+TagSize))
	return aead.Seal(dst, nonce[:], plain, nil)
}

// Conn is an established encrypted connection. It is not safe for concurrent
// writers or concurrent readers, but one reader and one writer may run in
// parallel.
type Conn struct {
	rw       io.ReadWriter
	send     cipher.AEAD
	recv     cipher.AEAD
	sendCtr  uint64
	recvCtr  uint64
	sendDead bool
	recvErr  error
	wbuf     []byte
	rbuf     []byte
}

// NewConn wraps rw with the session keys. isServer selects which key is used
// for which direction.
func NewConn(rw io.ReadWriter, keys SessionKeys, isServer bool) (*Conn, error) {
	c2s, err := chacha20poly1305.NewX(keys.C2S[:])
	if err != nil {
		return nil, err
	}
	s2c, err := chacha20poly1305.NewX(keys.S2C[:])
	if err != nil {
		return nil, err
	}
	c := &Conn{rw: rw, send: c2s, recv: s2c}
	if isServer {
		c.send, c.recv = s2c, c2s
	}
	return c, nil
}

// WriteFrame encrypts plain and writes it as one frame in a single Write.
func (c *Conn) WriteFrame(plain []byte) error {
	if len(plain) > MaxPlaintext {
		return ErrTooLarge
	}
	if c.sendDead || c.sendCtr == ^uint64(0) {
		c.sendDead = true
		return ErrCounter
	}
	c.wbuf = sealFrame(c.wbuf[:0], c.send, c.sendCtr, plain)
	c.sendCtr++
	_, err := c.rw.Write(c.wbuf)
	return err
}

// ReadFrame reads and decrypts the next frame. The returned slice is only
// valid until the next ReadFrame. After any error the Conn keeps failing.
func (c *Conn) ReadFrame() ([]byte, error) {
	if c.recvErr != nil {
		return nil, c.recvErr
	}
	plain, err := c.readFrame()
	if err != nil {
		c.recvErr = err
	}
	return plain, err
}

func (c *Conn) readFrame() ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.rw, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.LittleEndian.Uint16(hdr[:]))
	if n < TagSize {
		return nil, ErrDecrypt
	}
	if c.recvCtr == ^uint64(0) {
		return nil, ErrCounter
	}
	if cap(c.rbuf) < n {
		c.rbuf = make([]byte, n)
	}
	buf := c.rbuf[:n]
	if _, err := io.ReadFull(c.rw, buf); err != nil {
		return nil, err
	}
	nonce := frameNonce(c.recvCtr)
	plain, err := c.recv.Open(buf[:0], nonce[:], buf, nil)
	if err != nil {
		return nil, ErrDecrypt
	}
	c.recvCtr++
	return plain, nil
}
