package dot11

import (
	"bytes"
	"errors"
)

// Network is what a station needs to know to join an access point.
type Network struct {
	BSSID   [6]byte
	SSID    []byte
	Channel int
	Privacy bool
	RSN     []byte // the whole RSN element, or nil

	// The contents of the elements for 802.11n and 802.11ac, or nil.
	HT, HTOperation, VHT, VHTOperation []byte
}

// ParseNetwork reads a beacon or probe response. tuned is the channel to use
// if the frame does not name its own.
func ParseNetwork(f []byte, tuned int) (Network, bool) {
	b, ok := ParseBeacon(f, tuned)
	if !ok {
		return Network{}, false
	}
	n := Network{BSSID: [6]byte(f[16:22]), Channel: b.Channel, Privacy: f[34]&0x10 != 0}
	for ies := f[36:]; len(ies) >= 2 && 2+int(ies[1]) <= len(ies); ies = ies[2+int(ies[1]):] {
		e := ies[:2+int(ies[1])]
		switch {
		case e[0] == 0 && n.SSID == nil:
			n.SSID = bytes.Clone(e[2:])
		case e[0] == 48 && n.RSN == nil:
			n.RSN = bytes.Clone(e)
		case e[0] == 45 && len(e) == 2+26:
			n.HT = bytes.Clone(e[2:])
		case e[0] == 61 && len(e) == 2+22:
			n.HTOperation = bytes.Clone(e[2:])
		case e[0] == 191 && len(e) == 2+12:
			n.VHT = bytes.Clone(e[2:])
		case e[0] == 192 && len(e) >= 2+3:
			n.VHTOperation = bytes.Clone(e[2:])
		}
	}
	return n, true
}

// Fast is what a network offers beyond 802.11a/g, for a client with two
// antennas.
type Fast struct {
	VHT        bool // 802.11ac, otherwise 802.11n
	Width      int  // 20, 40 or 80 MHz
	ShortGuard bool // accepts the shorter guard interval
	LDPC       bool // accepts the better error correction
	// MCS holds for one and for two streams a bit for each modulation and
	// coding scheme that the network receives.
	MCS     [2]uint16
	Density byte // least time between frames of an aggregate, as in the element
	Length  byte // longest aggregate: 8 KiB, doubled this many times
}

// Fast returns what n offers beyond 802.11a/g, or false if it offers nothing.
func (n Network) Fast() (Fast, bool) {
	if n.HT == nil || n.HTOperation == nil || n.HT[3] == 0 {
		return Fast{}, false
	}
	capabilities := le.Uint16(n.HT)
	f := Fast{
		Width: 20, LDPC: capabilities&1 != 0, ShortGuard: capabilities&(1<<5) != 0,
		MCS:     [2]uint16{uint16(n.HT[3]), uint16(n.HT[4])},
		Density: n.HT[2] >> 2 & 7, Length: n.HT[2] & 3,
	}
	// Wide channels are for 5 GHz only: at 2.4 GHz they disturb the neighbours.
	if n.Channel <= 14 {
		return f, true
	}
	const above, below = 1, 3 // where the second channel is
	second := n.HTOperation[1] & 3
	if capabilities&(1<<1) != 0 && n.HTOperation[1]&(1<<2) != 0 && (second == above || second == below) && second == secondChannel(n.Channel) {
		f.Width, f.ShortGuard = 40, capabilities&(1<<6) != 0
	}
	if n.VHT == nil || n.VHTOperation == nil {
		return f, true
	}
	v := le.Uint32(n.VHT)
	f.VHT, f.LDPC = true, v&(1<<4) != 0
	if f.Width == 40 && n.VHTOperation[0] != 0 {
		f.Width, f.ShortGuard = 80, v&(1<<5) != 0
	}
	receives := le.Uint16(n.VHT[4:])
	for streams := range f.MCS {
		// Two bits for each number of streams: up to MCS 7, 8, 9, or none.
		f.MCS[streams] = [4]uint16{0x0ff, 0x1ff, 0x3ff, 0}[receives>>(2*streams)&3]
		if f.Width == 20 {
			f.MCS[streams] &= 0x1ff // MCS 9 does not exist there
		}
	}
	if f.MCS[0] == 0 {
		return Fast{}, false // damaged
	}
	return f, true
}

// secondChannel says on which side of a 5 GHz channel its partner in a 40 MHz
// channel is, as the HT operation element does.
func secondChannel(channel int) byte {
	first := 36
	if channel >= 149 {
		first = 149
	}
	if (channel-first)/4%2 == 0 {
		return 1
	}
	return 3
}

// Reasons why this client cannot join a network.
var (
	ErrWEP        = errors.New("the network uses WEP, which is not supported")
	ErrTKIP       = errors.New("the network still uses TKIP encryption (WPA/WPA2 mixed mode), which is not supported")
	ErrWPA3       = errors.New("the network needs WPA3, which is not supported")
	ErrEnterprise = errors.New("the network needs a user name (WPA2-Enterprise), which is not supported")
)

// Joinable returns nil if this client can join n: open networks, and
// WPA2-Personal with CCMP for both kinds of traffic.
func (n Network) Joinable() error {
	if n.RSN == nil {
		if n.Privacy {
			return ErrWEP // or WPA without RSN
		}
		return nil
	}
	v := n.RSN[2:]
	const ccmp, psk = "\x00\x0f\xac\x04", "\x00\x0f\xac\x02"
	if len(v) < 8 || string(v[2:6]) != ccmp {
		return ErrTKIP
	}
	list := func() (out []string, ok bool) {
		if len(v) < 2 || len(v) < 2+4*int(le.Uint16(v)) {
			return nil, false
		}
		count := int(le.Uint16(v))
		for i := range count {
			out = append(out, string(v[2+4*i:6+4*i]))
		}
		v = v[2+4*count:]
		return out, true
	}
	has := func(l []string, s string) bool {
		for _, x := range l {
			if x == s {
				return true
			}
		}
		return false
	}
	v = v[6:]
	ciphers, ok := list()
	if !ok || !has(ciphers, ccmp) {
		return ErrTKIP
	}
	akms, ok := list()
	const protectionRequired = 0x40
	if !ok || !has(akms, psk) || len(v) >= 2 && v[0]&protectionRequired != 0 {
		if has(akms, "\x00\x0f\xac\x01") || has(akms, "\x00\x0f\xac\x05") {
			return ErrEnterprise
		}
		return ErrWPA3
	}
	return nil
}
