package station

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
	"time"

	"go-workspace/internal/dot11"
	"go-workspace/internal/wpa"
)

var (
	client = [6]byte{2, 0, 0, 0, 0, 1}
	bssid  = [6]byte{2, 0, 0, 0, 0, 2}
	remote = [6]byte{2, 0, 0, 0, 0, 3}
	// What a WPA2 access point advertises; it differs from the client's.
	apRSN = []byte{48, 20, 1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 2, 0x0c, 0}
	gtk   = bytes.Repeat([]byte{0x67}, 16)
)

// accessPoint answers a station. Its cryptography is written separately from
// package wpa, so that the two check each other.
type accessPoint struct {
	t        *testing.T
	st       *Station
	password string // empty for an open network
	rsnInM3  []byte
	repeatM3 bool

	replay   uint64
	anonce   []byte
	ptk      []byte
	pn, gpn  uint64
	clientPN uint64
	received [][]byte // decrypted bodies from the client
	m4       int
	frames   chan []byte
}

func (a *accessPoint) Associated(aid uint16) error {
	if aid != 5 {
		a.t.Errorf("association ID %d", aid)
	}
	return nil
}

func (a *accessPoint) Transmit(f []byte, _ Kind) error {
	a.frames <- bytes.Clone(f)
	return nil
}

func (a *accessPoint) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-a.frames:
			a.handle(f)
		}
	}
}

func (a *accessPoint) send(fc0, fc1 byte, to [6]byte, body []byte) {
	h := make([]byte, 24)
	h[0], h[1] = fc0, fc1
	copy(h[4:], to[:])
	copy(h[10:], bssid[:])
	copy(h[16:], bssid[:])
	if fc0 == 0x08 {
		copy(h[16:], remote[:])
	}
	a.st.Handle(append(h, body...))
}

func (a *accessPoint) handle(f []byte) {
	switch f[0] {
	case 0xb0:
		a.send(0xb0, 0, client, []byte{0, 0, 2, 0, 0, 0})
	case 0x00:
		a.send(0x10, 0, client, []byte{1, 0, 0, 0, 5, 0xc0})
		if a.password != "" {
			a.message1()
		}
	case 0x08:
		body := f[24:]
		if f[1]&0x40 != 0 {
			pn := uint64(body[0]) | uint64(body[1])<<8
			if pn <= a.clientPN {
				a.t.Errorf("packet number %d reused", pn)
			}
			a.clientPN = pn
			body = a.ccm(f[:24], body[8:len(body)-8], pn, a.ptk[32:48])
		}
		if string(body[6:8]) == "\x88\x8e" {
			a.key(body[8:])
			return
		}
		a.received = append(a.received, body)
	}
}

func (a *accessPoint) message1() {
	a.anonce = bytes.Repeat([]byte{0x42}, 32)
	a.keyMessage(0x008a, a.anonce, nil, nil)
}

func (a *accessPoint) keyMessage(info uint16, nonce, data, mic []byte) {
	a.replay++
	m := make([]byte, 99)
	m[0], m[1], m[4] = 2, 3, 2
	binary.BigEndian.PutUint16(m[2:], uint16(95+len(data)))
	binary.BigEndian.PutUint16(m[5:], info)
	binary.BigEndian.PutUint64(m[9:], a.replay)
	copy(m[17:], nonce)
	binary.BigEndian.PutUint16(m[97:], uint16(len(data)))
	m = append(m, data...)
	if mic != nil {
		h := hmac.New(sha1.New, mic)
		h.Write(m)
		copy(m[81:97], h.Sum(nil))
	}
	a.send(0x08, 0x02, client, append([]byte("\xaa\xaa\x03\x00\x00\x00\x88\x8e"), m...))
}

func (a *accessPoint) key(m []byte) {
	info := binary.BigEndian.Uint16(m[5:])
	sent := bytes.Clone(m[81:97])
	clear(m[81:97])
	if info&0x200 == 0 { // message 2
		pmk, _ := wpa.MasterKey(a.password, []byte("test"))
		seed := slices.Concat([]byte("Pairwise key expansion\x00"), client[:], bssid[:])
		n := [][]byte{a.anonce, bytes.Clone(m[17:49])}
		slices.SortFunc(n, bytes.Compare)
		seed = append(append(append(seed, n[0]...), n[1]...), 0)
		a.ptk = nil
		for i := range 3 {
			h := hmac.New(sha1.New, pmk)
			seed[len(seed)-1] = byte(i)
			h.Write(seed)
			a.ptk = h.Sum(a.ptk)
		}
	}
	h := hmac.New(sha1.New, a.ptk[:16])
	h.Write(m)
	if !bytes.Equal(h.Sum(nil)[:16], sent) {
		if a.replay < 4 { // what access points do: try again, then hang up
			a.message1()
		} else {
			a.send(0xc0, 0, client, []byte{15, 0})
		}
		return
	}
	switch {
	case info&0x200 == 0:
		a.message3()
	case info&0x8 != 0:
		a.m4++
		if a.repeatM3 {
			a.repeatM3 = false
			a.message3()
		}
	}
}

func (a *accessPoint) message3() {
	data := slices.Concat(a.rsnInM3, []byte{0xdd, 22, 0, 0x0f, 0xac, 1, 1, 0}, gtk, []byte{0xdd, 0})
	for len(data)%8 != 0 {
		data = append(data, 0)
	}
	a.keyMessage(0x13ca, a.anonce, wrap(a.ptk[16:32], data), a.ptk[:16])
}

func wrap(kek, in []byte) []byte {
	block, _ := aes.NewCipher(kek)
	out := append(bytes.Repeat([]byte{0xa6}, 8), in...)
	n := len(in) / 8
	for j := range 6 {
		for i := 1; i <= n; i++ {
			b := append(bytes.Clone(out[:8]), out[8*i:8*i+8]...)
			block.Encrypt(b, b)
			b[7] ^= byte(n*j + i)
			copy(out, b[:8])
			copy(out[8*i:], b[8:])
		}
	}
	return out
}

// ccm runs the cipher without checking or making a MIC.
func (a *accessPoint) ccm(h, body []byte, pn uint64, key []byte) []byte {
	block, _ := aes.NewCipher(key)
	iv := make([]byte, 16)
	iv[0] = 1
	copy(iv[2:], h[10:16])
	binary.BigEndian.PutUint16(iv[12:], uint16(pn))
	iv[15] = 1
	out := make([]byte, len(body))
	cipher.NewCTR(block, iv).XORKeyStream(out, body)
	return out
}

func setup(t *testing.T, password, typed string) (*accessPoint, *Station, chan []byte, error) {
	n := dot11.Network{BSSID: bssid, SSID: []byte("test"), Channel: 44}
	if password != "" {
		n.Privacy, n.RSN = true, apRSN
	}
	a := &accessPoint{t: t, password: password, rsnInM3: apRSN, frames: make(chan []byte, 100)}
	got := make(chan []byte, 10)
	st, err := New(a, n, client, typed, func(f []byte) { got <- f })
	if err != nil {
		t.Fatal(err)
	}
	a.st = st
	return a, st, got, nil
}

func TestJoinWPA2(t *testing.T) {
	a, st, got, _ := setup(t, "correct horse", "correct horse")
	a.repeatM3 = true
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.run(ctx); close(done) }()
	if err := st.Join(ctx); err != nil {
		t.Fatal(err)
	}
	st.Send(slices.Concat(remote[:], client[:], []byte("\x08\x00hello")))

	// Unprotected data must not get in once keys are in use.
	a.send(0x08, 0x02, client, []byte("\xaa\xaa\x03\x00\x00\x00\x08\x00forged"))
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if a.m4 != 2 {
		t.Errorf("%d final handshake messages, want 2", a.m4)
	}
	if len(a.received) != 1 || string(a.received[0]) != "\xaa\xaa\x03\x00\x00\x00\x08\x00hello" {
		t.Errorf("access point received %q", a.received)
	}
	select {
	case f := <-got:
		t.Errorf("delivered an unprotected frame: %q", f)
	default:
	}
}

func TestJoinOpen(t *testing.T) {
	a, st, got, _ := setup(t, "", "")
	go a.run(t.Context())
	if err := st.Join(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.send(0x08, 0x02, client, []byte("\xaa\xaa\x03\x00\x00\x00\x08\x00hello"))
	if f := <-got; string(f) != string(client[:])+string(remote[:])+"\x08\x00hello" {
		t.Errorf("%q", f)
	}
	a.send(0xc0, 0, client, []byte{3, 0})
	if err := <-st.Lost(); err == nil {
		t.Error("a deauthentication went unnoticed")
	}
}

func TestWrongPassword(t *testing.T) {
	a, st, _, _ := setup(t, "correct horse", "wrong horse")
	go a.run(t.Context())
	if err := st.Join(t.Context()); !errors.Is(err, ErrPassword) {
		t.Errorf("got %v", err)
	}
}

func TestDowngrade(t *testing.T) {
	a, st, _, _ := setup(t, "correct horse", "correct horse")
	a.rsnInM3 = bytes.Clone(apRSN)
	a.rsnInM3[21] ^= 1
	go a.run(t.Context())
	if err := st.Join(t.Context()); !errors.Is(err, wpa.ErrDowngrade) {
		t.Errorf("got %v", err)
	}
}

func TestSilentAccessPoint(t *testing.T) {
	_, st, _, _ := setup(t, "", "")
	if err := st.Join(t.Context()); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("got %v", err)
	}
}

func TestSpoofedFramesAreIgnored(t *testing.T) {
	_, st, got, _ := setup(t, "", "")
	st.joined, st.up = true, true
	h := make([]byte, 24)
	h[0], h[1] = 0x08, 0x02
	copy(h[4:], client[:])
	copy(h[10:], remote[:]) // not the access point
	st.Handle(append(h, "\xaa\xaa\x03\x00\x00\x00\x08\x00x"...))
	select {
	case f := <-got:
		t.Errorf("delivered %q", f)
	default:
	}
}

func FuzzHandle(f *testing.F) {
	f.Add([]byte{8, 2})
	f.Fuzz(func(t *testing.T, b []byte) {
		n := dot11.Network{BSSID: bssid, SSID: []byte("test"), Channel: 1, Privacy: true, RSN: apRSN}
		st, _ := New(&accessPoint{t: t, frames: make(chan []byte, 10)}, n, client, "12345678", func([]byte) {})
		st.joined = true
		h := make([]byte, 24)
		h[0], h[1] = 0x08, 0x02
		copy(h[4:], client[:])
		copy(h[10:], bssid[:])
		st.Handle(b)
		st.Handle(append(h, b...))
	})
}
