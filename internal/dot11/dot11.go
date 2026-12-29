// Package dot11 reads the parts of 802.11 management frames that describe a
// network.
package dot11

import (
	"encoding/binary"
	"net"
	"strings"
)

var le = binary.LittleEndian

// BSS is one access point radio, as its beacons describe it.
type BSS struct {
	BSSID    string `json:"bssid"`
	SSID     string `json:"ssid"` // empty when hidden
	Channel  int    `json:"channel"`
	Width    int    `json:"width_mhz"`
	Security string `json:"security"`
	Standard string `json:"standard"`
	Signal   int    `json:"signal_dbm"`
	Beacons  int    `json:"beacons"`
	// Problem says why this client cannot join, and is empty if it can.
	Problem string `json:"problem,omitempty"`
}

// ParseBeacon decodes a beacon or probe response. tuned is the channel to
// report if the frame does not name its own.
func ParseBeacon(f []byte, tuned int) (BSS, bool) {
	const header, fixed = 24, 12
	// Frame control: version 0, type management, subtype 8 or 5.
	if len(f) < header+fixed || f[0] != 0x80 && f[0] != 0x50 {
		return BSS{}, false
	}
	b := BSS{BSSID: net.HardwareAddr(f[16:22]).String(), Channel: tuned, Width: 20, Standard: "a/b/g"}
	private := le.Uint16(f[header+10:])&0x10 != 0
	var rsn, wpa string

	for ies := f[header+fixed:]; len(ies) >= 2; {
		id, n := ies[0], int(ies[1])
		if 2+n > len(ies) {
			break // truncated
		}
		v := ies[2 : 2+n]
		ies = ies[2+n:]
		switch {
		case id == 0:
			b.SSID = ssid(v)
		case id == 3 && n >= 1: // DS parameter set
			b.Channel = int(v[0])
		case id == 45:
			b.Standard = "n"
		case id == 48:
			rsn = suites(v)
		case id == 61 && n >= 2: // HT operation
			b.Channel = int(v[0])
			if v[1]&3 != 0 {
				b.Width = max(b.Width, 40)
			}
		case id == 192 && n >= 3: // VHT operation
			if v[0] == 1 {
				b.Width = 80
				if d := int(v[2]) - int(v[1]); v[2] != 0 && (d == 8 || d == -8) {
					b.Width = 160
				}
			} else if v[0] == 2 {
				b.Width = 160
			}
		case id == 191 && b.Standard != "ax" && b.Standard != "be":
			b.Standard = "ac"
		case id == 255 && n >= 1 && v[0] == 35 && b.Standard != "be":
			b.Standard = "ax"
		case id == 255 && n >= 1 && v[0] == 108:
			b.Standard = "be"
		case id == 221 && n >= 6 && string(v[:4]) == "\x00\x50\xf2\x01":
			wpa = "WPA"
		}
	}
	switch {
	case rsn != "" && wpa != "":
		b.Security = wpa + "/" + rsn
	case rsn != "" || wpa != "":
		b.Security = rsn + wpa
	case private:
		b.Security = "WEP"
	default:
		b.Security = "open"
	}
	return b, true
}

// ssid returns the name with control characters replaced, because any nearby
// station can choose these bytes and they end up on a terminal.
func ssid(v []byte) string {
	if strings.Trim(string(v), "\x00") == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f && r < 0xa0 || r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return '\ufffd'
		}
		return r
	}, strings.ToValidUTF8(string(v), "\ufffd"))
}

// suites names the key management methods in an RSN element.
func suites(v []byte) string {
	list := func(off int) ([]byte, int) { // a count, then 4-byte selectors
		if off+2 > len(v) {
			return nil, len(v)
		}
		end := off + 2 + 4*int(le.Uint16(v[off:]))
		if end > len(v) {
			return nil, len(v)
		}
		return v[off+2 : end], end
	}
	_, next := list(6) // version and group cipher come first
	akms, _ := list(next)
	var psk, sae, eap, owe bool
	for ; len(akms) >= 4; akms = akms[4:] {
		if string(akms[:3]) != "\x00\x0f\xac" {
			continue
		}
		switch akms[3] {
		case 2, 4, 6:
			psk = true
		case 8, 9, 24, 25:
			sae = true
		case 1, 3, 5, 11, 12, 13:
			eap = true
		case 18:
			owe = true
		}
	}
	switch {
	case psk && sae:
		return "WPA2/WPA3"
	case sae:
		return "WPA3"
	case owe:
		return "OWE"
	case eap:
		return "WPA2-EAP"
	}
	return "WPA2"
}
