// Package wpa implements the client side of WPA2-Personal: the key hierarchy,
// the four-way and group handshakes, and CCMP frame protection.
package wpa

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
)

// MasterKey derives the pairwise master key from a passphrase.
func MasterKey(passphrase string, ssid []byte) ([]byte, error) {
	if n := len(passphrase); n < 8 || n > 63 {
		return nil, fmt.Errorf("a WiFi password has 8 to 63 characters, this one has %d", n)
	}
	return pbkdf2.Key(sha1.New, passphrase, ssid, 4096, 32)
}

// prf is the PRF of IEEE 802.11 12.7.1.2.
func prf(key []byte, label string, data []byte, size int) []byte {
	var out []byte
	for i := byte(0); len(out) < size; i++ {
		h := hmac.New(sha1.New, key)
		h.Write([]byte(label))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{i})
		out = h.Sum(out)
	}
	return out[:size]
}

// pairwise holds the keys of one association: for confirming handshake
// messages, for unwrapping group keys, and for traffic.
type pairwise struct{ confirm, encrypt, traffic []byte }

func derive(master []byte, a, b [6]byte, nonceA, nonceB []byte) pairwise {
	ordered := func(x, y []byte) []byte {
		if string(x) > string(y) {
			x, y = y, x
		}
		return append(append([]byte{}, x...), y...)
	}
	k := prf(master, "Pairwise key expansion", append(ordered(a[:], b[:]), ordered(nonceA, nonceB)...), 48)
	return pairwise{k[:16], k[16:32], k[32:48]}
}

var errUnwrap = errors.New("wpa: key data failed its integrity check")

// unwrap is the AES key unwrap of RFC 3394.
func unwrap(kek, in []byte) ([]byte, error) {
	if len(in) < 24 || len(in)%8 != 0 {
		return nil, errUnwrap
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	n := len(in)/8 - 1
	var b [16]byte
	copy(b[:8], in)
	out := append([]byte{}, in[8:]...)
	for t := 6 * n; t > 0; t-- {
		r := out[(t-1)%n*8:][:8]
		binary.BigEndian.PutUint64(b[:], binary.BigEndian.Uint64(b[:])^uint64(t))
		copy(b[8:], r)
		block.Decrypt(b[:], b[:])
		copy(r, b[8:])
	}
	if subtle.ConstantTimeCompare(b[:8], []byte{0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6}) != 1 {
		return nil, errUnwrap
	}
	return out, nil
}

const (
	ccmpHeader = 8
	ccmpMIC    = 8
)

var errDecrypt = errors.New("wpa: frame failed its integrity check")

// ccm is AES-CCM with an 8-byte MIC and a 13-byte nonce, as CCMP uses it.
type ccm struct{ block cipher.Block }

// crypt encrypts or decrypts in place with the counter blocks from 1.
func (c ccm) crypt(nonce, data []byte) {
	iv := [16]byte{0: 1}
	copy(iv[1:], nonce)
	iv[15] = 1
	cipher.NewCTR(c.block, iv[:]).XORKeyStream(data, data)
}

// mic authenticates the plain text and the additional data.
func (c ccm) mic(nonce, aad, data []byte) [ccmpMIC]byte {
	b := [16]byte{0: 1<<6 | (ccmpMIC-2)/2<<3 | 1}
	copy(b[1:], nonce)
	binary.BigEndian.PutUint16(b[14:], uint16(len(data)))
	c.block.Encrypt(b[:], b[:])
	absorb := func(p []byte) {
		for len(p) > 0 {
			n := subtle.XORBytes(b[:], b[:], p)
			c.block.Encrypt(b[:], b[:])
			p = p[n:]
		}
	}
	absorb(append(binary.BigEndian.AppendUint16(nil, uint16(len(aad))), aad...))
	absorb(data)
	s := [16]byte{0: 1} // counter block 0
	copy(s[1:], nonce)
	c.block.Encrypt(s[:], s[:])
	var out [ccmpMIC]byte
	subtle.XORBytes(out[:], b[:ccmpMIC], s[:ccmpMIC])
	return out
}

// protection returns the CCMP nonce and additional data for a data frame
// whose MAC header is h.
func protection(h []byte, pn uint64) (nonce, aad []byte) {
	const subtypeRetryPowerMore, protected = 0x3870, 0x4000
	fc := binary.LittleEndian.Uint16(h)&^subtypeRetryPowerMore | protected
	aad = binary.LittleEndian.AppendUint16(nil, fc)
	aad = append(aad, h[4:22]...)
	aad = append(aad, h[22]&0x0f, 0) // the fragment number, without the sequence
	var priority byte
	if len(h) == 26 { // QoS data
		priority = h[24] & 0x0f
		aad = append(aad, priority, 0)
	}
	nonce = append(append(nonce, priority), h[10:16]...)
	for shift := 40; shift >= 0; shift -= 8 {
		nonce = append(nonce, byte(pn>>shift))
	}
	return nonce, aad
}

// seal returns the protected form of body: CCMP header, cipher text and MIC.
func (c ccm) seal(h, body []byte, pn uint64, keyID byte) []byte {
	nonce, aad := protection(h, pn)
	out := make([]byte, 0, ccmpHeader+len(body)+ccmpMIC)
	out = append(out, byte(pn), byte(pn>>8), 0, 0x20|keyID<<6, byte(pn>>16), byte(pn>>24), byte(pn>>32), byte(pn>>40))
	out = append(out, body...)
	mic := c.mic(nonce, aad, body)
	out = append(out, mic[:]...)
	c.crypt(nonce, out[ccmpHeader:ccmpHeader+len(body)])
	return out
}

// split reads the packet number and key ID from a CCMP header.
func split(body []byte) (pn uint64, keyID byte, ok bool) {
	if len(body) < ccmpHeader+ccmpMIC || body[3]&0x20 == 0 {
		return 0, 0, false
	}
	pn = uint64(body[0]) | uint64(body[1])<<8
	for i, b := range body[4:8] {
		pn |= uint64(b) << (16 + 8*i)
	}
	return pn, body[3] >> 6, true
}

func (c ccm) open(h, body []byte, pn uint64) ([]byte, error) {
	nonce, aad := protection(h, pn)
	end := len(body) - ccmpMIC
	out := append([]byte{}, body[ccmpHeader:end]...)
	c.crypt(nonce, out)
	mic := c.mic(nonce, aad, out)
	if subtle.ConstantTimeCompare(mic[:], body[end:]) != 1 {
		return nil, errDecrypt
	}
	return out, nil
}
