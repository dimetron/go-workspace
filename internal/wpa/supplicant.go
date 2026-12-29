package wpa

import (
	"bytes"
	"crypto/aes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
)

// Element is the RSN element that this client offers: CCMP for both kinds of
// traffic, a pre-shared key, and no management frame protection.
var Element = []byte{48, 20, 1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 2, 0, 0}

const (
	infoVersion   = 0x0007
	infoPairwise  = 0x0008
	infoInstall   = 0x0040
	infoAck       = 0x0080
	infoMIC       = 0x0100
	infoSecure    = 0x0200
	infoEncrypted = 0x1000

	versionAES = 2 // HMAC-SHA1 confirmation, AES key wrap

	keyFrame   = 4 + 95 // EAPOL header and an EAPOL-Key body without key data
	offInfo    = 5
	offReplay  = 9
	offNonce   = 17
	offRSC     = 65
	offMIC     = 81
	offDataLen = 97
)

// Errors that end an attempt to connect.
var (
	ErrDowngrade = errors.New("the access point's security settings changed during the handshake, which can mean an attack")
	errMessage   = errors.New("wpa: malformed or unexpected handshake message")
)

// receiveKey is one traffic key with replay counters, one for each priority.
type receiveKey struct {
	raw  []byte
	ccm  ccm
	last [16]uint64
}

func newKey(raw []byte, rsc uint64) (*receiveKey, error) {
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	k := &receiveKey{raw: raw, ccm: ccm{block}}
	for i := range k.last {
		k.last[i] = rsc
	}
	return k, nil
}

// Supplicant is the client side of one association. It is not safe for
// concurrent use.
type Supplicant struct {
	master  []byte
	station [6]byte
	ap      [6]byte
	element []byte // the RSN element from the access point's beacons
	nonce   [32]byte

	keys     pairwise // of the handshake in progress
	pending  bool     // keys are derived but not yet confirmed by message 3
	replay   uint64
	seen     bool // replay is valid
	pair     *receiveKey
	group    [4]*receiveKey
	sent     uint64 // last packet number
	attempts int
}

// New prepares for a handshake. element is the access point's RSN element.
func New(master []byte, station, ap [6]byte, element []byte) *Supplicant {
	s := &Supplicant{master: master, station: station, ap: ap, element: element}
	rand.Read(s.nonce[:])
	return s
}

// Ready reports whether traffic keys are installed.
func (s *Supplicant) Ready() bool { return s.pair != nil }

// Attempts counts the first messages of the handshake that arrived. More than
// a few without Ready mean that the access point rejects the password.
func (s *Supplicant) Attempts() int { return s.attempts }

// Handle processes one EAPOL frame. If reply is not nil the caller must send
// it, protected if the keys were already installed before this call, and then
// call installed, if that is not nil.
func (s *Supplicant) Handle(frame []byte) (reply []byte, installed func(), err error) {
	if len(frame) < keyFrame || frame[1] != 3 || frame[4] != 2 {
		return nil, nil, errMessage
	}
	size := 4 + int(binary.BigEndian.Uint16(frame[2:]))
	info := binary.BigEndian.Uint16(frame[offInfo:])
	dataLen := int(binary.BigEndian.Uint16(frame[offDataLen:]))
	if size > len(frame) || size != keyFrame+dataLen || info&infoVersion != versionAES || info&infoAck == 0 {
		return nil, nil, errMessage
	}
	frame = frame[:size]
	replay := binary.BigEndian.Uint64(frame[offReplay:])
	if s.seen && replay <= s.replay {
		return nil, nil, errMessage // replayed
	}
	nonce := frame[offNonce : offNonce+32]
	data := frame[keyFrame:]

	if info&infoMIC == 0 { // message 1: nothing in it is authenticated
		if info&infoPairwise == 0 {
			return nil, nil, errMessage
		}
		s.keys = derive(s.master, s.ap, s.station, nonce, s.nonce[:])
		s.pending = true
		s.attempts++
		return s.message(infoPairwise, replay, s.nonce[:], Element), nil, nil
	}

	if s.keys.confirm == nil || !validMIC(s.keys.confirm, frame) {
		return nil, nil, errMessage
	}
	if info&infoEncrypted == 0 || info&infoSecure == 0 {
		return nil, nil, errMessage
	}
	if data, err = unwrap(s.keys.encrypt, data); err != nil {
		return nil, nil, err
	}
	element, groupKey, id := keyData(data)
	rsc := uint64(0)
	for i, b := range frame[offRSC : offRSC+6] {
		rsc |= uint64(b) << (8 * i)
	}

	if info&infoPairwise == 0 { // group key handshake
		if s.pair == nil || groupKey == nil {
			return nil, nil, errMessage
		}
		s.replay, s.seen = replay, true
		if err := s.setGroup(id, groupKey, rsc); err != nil {
			return nil, nil, err
		}
		return s.message(infoSecure, replay, nil, nil), nil, nil
	}

	// Message 3.
	if info&infoInstall == 0 || groupKey == nil {
		return nil, nil, errMessage
	}
	if !bytes.Equal(element, s.element) {
		return nil, nil, ErrDowngrade
	}
	s.replay, s.seen = replay, true
	if err := s.setGroup(id, groupKey, rsc); err != nil {
		return nil, nil, err
	}
	reply = s.message(infoPairwise|infoSecure, replay, nil, nil)
	if !s.pending {
		return reply, nil, nil // a repeat: installing again would reuse nonces
	}
	return reply, func() {
		if k, err := newKey(s.keys.traffic, 0); err == nil && s.pending {
			s.pair, s.sent, s.pending = k, 0, false
		}
	}, nil
}

// setGroup installs a group key, unless it is the one in use: that would
// reset its replay counter.
func (s *Supplicant) setGroup(id byte, raw []byte, rsc uint64) error {
	if old := s.group[id]; old != nil && bytes.Equal(old.raw, raw) {
		return nil
	}
	k, err := newKey(raw, rsc)
	if err == nil {
		s.group[id] = k
	}
	return err
}

// keyData finds the RSN element and the group key.
func keyData(data []byte) (element, key []byte, id byte) {
	for len(data) >= 2 && 2+int(data[1]) <= len(data) {
		e := data[:2+int(data[1])]
		data = data[len(e):]
		switch {
		case e[0] == 48 && element == nil:
			element = e
		case e[0] == 0xdd && len(e) == 24 && string(e[2:6]) == "\x00\x0f\xac\x01":
			key, id = append([]byte{}, e[8:24]...), e[6]&3
		}
	}
	return element, key, id
}

// message builds a handshake message from this client.
func (s *Supplicant) message(info uint16, replay uint64, nonce, data []byte) []byte {
	f := make([]byte, keyFrame, keyFrame+len(data))
	f[0], f[1] = 1, 3
	binary.BigEndian.PutUint16(f[2:], uint16(keyFrame-4+len(data)))
	f[4] = 2
	binary.BigEndian.PutUint16(f[offInfo:], info|infoMIC|versionAES)
	binary.BigEndian.PutUint64(f[offReplay:], replay)
	copy(f[offNonce:], nonce)
	binary.BigEndian.PutUint16(f[offDataLen:], uint16(len(data)))
	f = append(f, data...)
	copy(f[offMIC:], frameMIC(s.keys.confirm, f))
	return f
}

func frameMIC(key, frame []byte) []byte {
	h := hmac.New(sha1.New, key)
	h.Write(frame[:offMIC])
	h.Write(make([]byte, 16))
	h.Write(frame[offMIC+16:])
	return h.Sum(nil)[:16]
}

func validMIC(key, frame []byte) bool {
	return hmac.Equal(frameMIC(key, frame), frame[offMIC:offMIC+16])
}

// Protect encrypts the body of a data frame with MAC header h.
func (s *Supplicant) Protect(h, body []byte) []byte {
	s.sent++
	return s.pair.ccm.seal(h, body, s.sent, 0)
}

// Open decrypts the body of a received data frame with MAC header h. It
// rejects replayed frames.
func (s *Supplicant) Open(h, body []byte) ([]byte, error) {
	pn, id, ok := split(body)
	if !ok {
		return nil, errDecrypt
	}
	key := s.pair
	if h[4]&1 != 0 { // group addressed
		key = s.group[id]
	}
	if key == nil {
		return nil, errDecrypt
	}
	priority := 0
	if len(h) == 26 {
		priority = int(h[24] & 0x0f)
	}
	if pn <= key.last[priority] {
		return nil, errDecrypt
	}
	out, err := key.ccm.open(h, body, pn)
	if err == nil {
		key.last[priority] = pn
	}
	return out, err
}
