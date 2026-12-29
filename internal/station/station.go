// Package station joins an 802.11 network as an ordinary client and turns
// Ethernet frames into 802.11 data frames and back. It uses 802.11n and ac when
// the network has them. There is no power saving and no roaming.
package station

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"go-workspace/internal/dot11"
	"go-workspace/internal/wpa"
)

// Kind tells the radio how to send a frame.
type Kind int

const (
	Management Kind = iota // lowest rate, management queue
	Robust                 // lowest rate, data queue
	Data                   // the best rate for the link
	Aggregated             // the same, and may be sent together with others
)

// Radio sends frames. A frame is a MAC header and body without checksum.
type Radio interface {
	Transmit(frame []byte, kind Kind) error
	// Associated tells the radio its association ID.
	Associated(aid uint16) error
}

// Errors that a user can act on.
var (
	ErrPassword = errors.New("the network did not accept the password")
	ErrNoAnswer = errors.New("the access point did not answer")
	ErrLost     = errors.New("the connection to the access point was lost")
)

const (
	attempts      = 5
	answerTimeout = 400 * time.Millisecond
	keyTimeout    = 8 * time.Second
	beaconTimeout = 6 * time.Second

	ethernetHeader = 14
	macHeader      = 24
	typeEAPOL      = 0x888e
)

var (
	le   = binary.LittleEndian
	be   = binary.BigEndian
	snap = []byte{0xaa, 0xaa, 3, 0, 0, 0}
)

// Station is one client of one access point.
type Station struct {
	radio   Radio
	network dot11.Network
	mac     [6]byte
	deliver func(ethernet []byte)

	answers chan []byte   // authentication and association responses
	ready   chan struct{} // closed when data may flow
	lost    chan error    // the first reason why the link ended

	mu         sync.Mutex // guards the fields below
	keys       *wpa.Supplicant
	joined     bool
	up         bool
	sequence   uint16
	lastBeacon time.Time
	lastSeq    [17]int // sequence control of the last frame by priority, to drop repeats
	downgrade  bool
	aggregate  bool // the access point acknowledges many frames at once
	blockAsked int  // how often it was asked to
	blockToken byte

	fast    bool        // the network does 802.11n or ac; constant
	speed   dot11.Fast  // if fast
	windows [16]*window // by priority; only Handle uses them
}

// New prepares to join network with the given address. deliver receives
// Ethernet frames, one at a time. passphrase is ignored for open networks.
func New(radio Radio, network dot11.Network, mac [6]byte, passphrase string, deliver func([]byte)) (*Station, error) {
	if err := network.Joinable(); err != nil {
		return nil, err
	}
	s := &Station{
		radio: radio, network: network, mac: mac, deliver: deliver,
		answers: make(chan []byte, 4), ready: make(chan struct{}), lost: make(chan error, 1),
		lastBeacon: time.Now(),
	}
	for i := range s.lastSeq {
		s.lastSeq[i] = -1
	}
	s.speed, s.fast = network.Fast()
	if network.RSN != nil {
		master, err := wpa.MasterKey(passphrase, network.SSID)
		if err != nil {
			return nil, err
		}
		s.keys = wpa.New(master, mac, network.BSSID, network.RSN)
	}
	return s, nil
}

// Lost delivers the reason when an established link ends.
func (s *Station) Lost() <-chan error { return s.lost }

func (s *Station) end(err error) {
	select {
	case s.lost <- err:
	default:
	}
}

// Join authenticates, associates and completes the key handshake. Handle must
// receive frames meanwhile.
func (s *Station) Join(ctx context.Context) error {
	open := []byte{0, 0, 1, 0, 0, 0} // open system, first message
	answer, err := s.ask(ctx, 0xb0, open, func(b []byte) bool { return len(b) >= 6 && le.Uint16(b[2:]) == 2 })
	if err != nil {
		return err
	}
	if code := le.Uint16(answer[4:]); code != 0 {
		return fmt.Errorf("the access point refused to talk to this adapter (status %d)", code)
	}

	s.mu.Lock()
	s.joined = true // the handshake may start before the answer is processed
	s.mu.Unlock()
	answer, err = s.ask(ctx, 0x00, s.associationRequest(), func(b []byte) bool { return len(b) >= 6 })
	if err != nil {
		return err
	}
	switch code := le.Uint16(answer[2:]); code {
	case 0:
	case 17:
		return errors.New("the access point has too many clients")
	case 18:
		return errors.New("the access point does not accept 802.11a/g clients")
	default:
		return fmt.Errorf("the access point refused the connection (status %d)", code)
	}
	if err := s.radio.Associated(le.Uint16(answer[4:]) & 0x3fff); err != nil {
		return err
	}

	s.mu.Lock()
	s.lastBeacon = time.Now()
	if s.keys == nil && !s.up {
		s.up = true
		close(s.ready)
	}
	s.mu.Unlock()
	select {
	case <-s.ready:
		return nil
	case err := <-s.lost:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.downgrade {
			return wpa.ErrDowngrade
		}
		if s.keys != nil && s.keys.Attempts() > 0 {
			return ErrPassword // it hangs up after a wrong answer
		}
		return err
	case <-time.After(keyTimeout):
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.keys.Attempts() > 1 {
			return ErrPassword
		}
		return ErrNoAnswer
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ask sends a management frame until an answer that ok accepts arrives.
// Answers are passed without their MAC header.
func (s *Station) ask(ctx context.Context, subtype byte, body []byte, ok func([]byte) bool) ([]byte, error) {
	want := map[byte]byte{0xb0: 0xb0, 0x00: 0x10}[subtype]
	for range attempts {
		if err := s.radio.Transmit(append(s.header(subtype, 0, s.network.BSSID, s.network.BSSID), body...), Management); err != nil {
			return nil, err
		}
		timeout := time.After(answerTimeout)
	wait:
		for {
			select {
			case f := <-s.answers:
				if f[0] == want && ok(f[macHeader:]) {
					return f[macHeader:], nil
				}
			case <-timeout:
				break wait
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return nil, ErrNoAnswer
}

func (s *Station) associationRequest() []byte {
	capabilities := uint16(0x0401) // infrastructure, short slot time
	if s.network.Privacy {
		capabilities |= 0x10
	}
	b := le.AppendUint16(nil, capabilities)
	b = le.AppendUint16(b, 1) // listen interval
	b = append(b, 0, byte(len(s.network.SSID)))
	b = append(b, s.network.SSID...)
	// Rates in units of 500 kbit/s; the high bit marks basic rates.
	if s.network.Channel <= 14 {
		b = append(b, 1, 8, 0x82, 0x84, 0x8b, 0x96, 12, 18, 24, 36, 50, 4, 48, 72, 96, 108)
	} else {
		b = append(b, 1, 8, 0x8c, 18, 0x98, 36, 0xb0, 72, 96, 108)
	}
	if s.network.RSN != nil {
		b = append(b, wpa.Element...)
	}
	if s.fast {
		b = append(b, fastElements(s.speed)...)
	}
	return b
}

// header builds a MAC header for a frame to the access point.
func (s *Station) header(fc0, fc1 byte, to, third [6]byte) []byte {
	h := make([]byte, macHeader, macHeader+64)
	h[0], h[1] = fc0, fc1
	copy(h[4:], to[:])
	copy(h[10:], s.mac[:])
	copy(h[16:], third[:])
	return h
}

// Leave tells the access point that this station goes away.
func (s *Station) Leave() error {
	const leaving = 3
	return s.radio.Transmit(append(s.header(0xc0, 0, s.network.BSSID, s.network.BSSID), leaving, 0), Management)
}

// Watch ends the link when beacons stop, and has the access point accept
// aggregates. It returns with ctx.
func (s *Station) Watch(ctx context.Context) {
	for {
		s.askBlockAck()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
			s.mu.Lock()
			quiet := time.Since(s.lastBeacon)
			s.mu.Unlock()
			if quiet > beaconTimeout {
				s.end(ErrLost)
				return
			}
		}
	}
}

// Send transmits one Ethernet frame. It drops frames while the link is down.
func (s *Station) Send(ethernet []byte) error {
	if len(ethernet) < ethernetHeader {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.up {
		return nil
	}
	kind := Data
	if s.aggregate {
		kind = Aggregated
	} else if ethernet[0]&1 != 0 {
		kind = Robust
	}
	return s.sendData([6]byte(ethernet), ethernet[12:], kind)
}

// sendData sends typed, an EtherType and payload, to a station by way of the
// access point. The caller holds s.mu.
func (s *Station) sendData(to [6]byte, typed []byte, kind Kind) error {
	const data, withPriority, toDS, protected = 0x08, 0x80, 0x01, 0x40
	h := s.header(data, toDS, s.network.BSSID, to)
	if s.fast {
		h[0] |= withPriority
		h = append(h, bestEffort, 0)
	}
	s.sequence = (s.sequence + 1) & 0xfff
	le.PutUint16(h[22:], s.sequence<<4)
	body := append(append(make([]byte, 0, len(snap)+len(typed)), snap...), typed...)
	if s.keys != nil && s.keys.Ready() {
		h[1] |= protected
		body = s.keys.Protect(h, body)
	}
	return s.radio.Transmit(append(h, body...), kind)
}

// Handle processes one received frame. It must not run concurrently with
// itself, and does not keep f.
func (s *Station) Handle(f []byte) {
	if len(f) < macHeader || f[0]&3 != 0 || [6]byte(f[10:]) != s.network.BSSID {
		return
	}
	now := time.Now()
	for _, w := range s.windows {
		if w != nil {
			w.expire(now, s.handleData) // beacons make sure that this runs
		}
	}
	group := f[4]&1 != 0
	if !group && [6]byte(f[4:]) != s.mac {
		return
	}
	switch f[0] & 0x0c {
	case 0x00:
		s.handleManagement(f)
	case 0x08:
		const qos, noData = 0x80, 0x40
		if f[0]&(qos|noData) == qos && !group && len(f) >= macHeader+2 && f[22]&0x0f == 0 {
			if w := s.windows[f[24]&0xf]; w != nil {
				w.accept(f, now, s.handleData)
				return
			}
		}
		s.handleData(f)
	}
}

func (s *Station) handleManagement(f []byte) {
	switch f[0] {
	case 0x80: // beacon
		s.mu.Lock()
		s.lastBeacon = time.Now()
		s.mu.Unlock()
	case 0xb0, 0x10: // authentication and association responses
		select {
		case s.answers <- bytes.Clone(f):
		default:
		}
	case actionFrame:
		s.mu.Lock()
		joined := s.joined
		s.mu.Unlock()
		if joined && s.fast && f[4]&1 == 0 {
			s.handleBlockAck(f[macHeader:])
		}
	case 0xc0, 0xa0: // deauthentication and disassociation
		s.mu.Lock()
		joined := s.joined
		s.mu.Unlock()
		if joined && len(f) >= macHeader+2 {
			s.end(fmt.Errorf("the access point ended the connection (reason %d)", le.Uint16(f[macHeader:])))
		}
	}
}

func (s *Station) handleData(f []byte) {
	group := f[4]&1 != 0
	const (
		qos, noData       = 0x80, 0x40
		toDS, fromDS      = 0x01, 0x02
		more, retry, priv = 0x04, 0x08, 0x40
		aggregate         = 0x80
	)
	size, priority := macHeader, len(s.lastSeq)-1
	if f[0]&qos != 0 && len(f) >= macHeader+2 {
		size, priority = macHeader+2, int(f[24]&0xf)
	}
	if f[0]&noData != 0 || f[1]&(toDS|fromDS) != fromDS || f[1]&more != 0 || len(f) < size || f[22]&0x0f != 0 {
		return // no payload, not from the network, or a fragment
	}
	h, body := f[:size], f[size:]
	parts := f[0]&qos != 0 && h[24]&aggregate != 0
	if parts && (!s.fast || group) || !parts && [6]byte(f[16:]) == s.mac {
		return // an aggregate that was not announced, or our own broadcast
	}

	s.mu.Lock()
	sequence := int(le.Uint16(f[22:]))
	repeat := f[1]&retry != 0 && sequence == s.lastSeq[priority]
	if !group {
		s.lastSeq[priority] = sequence
	}
	if repeat || !s.joined {
		s.mu.Unlock()
		return
	}
	protected := f[1]&priv != 0
	if protected {
		var err error
		if s.keys == nil || !s.keys.Ready() {
			err = errors.New("no keys")
		} else {
			body, err = s.keys.Open(h, body)
		}
		if err != nil {
			s.mu.Unlock()
			return
		}
	}
	allowed := s.up && (protected || s.keys == nil)
	if parts {
		s.mu.Unlock()
		if allowed {
			split(body, func(addresses, contents []byte) {
				if len(contents) >= len(snap)+2 && bytes.HasPrefix(contents, snap) && be.Uint16(contents[len(snap):]) != typeEAPOL &&
					(addresses[0]&1 != 0 || [6]byte(addresses) == s.mac) && [6]byte(addresses[6:]) != s.mac {
					s.deliver(append(bytes.Clone(addresses), contents[len(snap):]...))
				}
			})
		}
		return
	}
	if len(body) < len(snap)+2 || !bytes.Equal(body[:len(snap)], snap) {
		s.mu.Unlock()
		return
	}
	typed := body[len(snap):]
	if be.Uint16(typed) == typeEAPOL {
		if s.keys != nil && !group {
			s.handshake(typed[2:])
		}
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if allowed {
		frame := make([]byte, 0, ethernetHeader+len(typed))
		frame = append(frame, f[4:10]...)
		frame = append(frame, f[16:22]...)
		s.deliver(append(frame, typed...))
	}
}

// handshake passes a key message to the supplicant. The caller holds s.mu.
func (s *Station) handshake(message []byte) {
	reply, installed, err := s.keys.Handle(message)
	if errors.Is(err, wpa.ErrDowngrade) {
		s.downgrade = true
		s.end(err)
	}
	if err != nil || reply == nil {
		return
	}
	typed := append(be.AppendUint16(nil, typeEAPOL), reply...)
	if err := s.sendData(s.network.BSSID, typed, Robust); err != nil {
		s.end(err)
		return
	}
	if installed != nil {
		installed()
	}
	if s.keys.Ready() && !s.up {
		s.up = true
		close(s.ready)
	}
}
