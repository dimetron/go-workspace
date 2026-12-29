package dot11

import (
	"slices"
	"testing"
)

func beacon(caps byte, ies ...[]byte) []byte {
	f := make([]byte, 36)
	f[0] = 0x80
	copy(f[16:], []byte{2, 0, 0, 0, 0, 1})
	f[34] = caps
	return slices.Concat(append([][]byte{f}, ies...)...)
}

func ie(id byte, v ...byte) []byte { return append([]byte{id, byte(len(v))}, v...) }

func rsnWith(akms ...byte) []byte {
	v := []byte{1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 4, byte(len(akms)), 0}
	for _, a := range akms {
		v = append(v, 0, 0x0f, 0xac, a)
	}
	return ie(48, v...)
}

func TestParseBeacon(t *testing.T) {
	b, ok := ParseBeacon(beacon(0x10, ie(0, []byte("home")...), rsnWith(2, 8), ie(45, 0), ie(61, 44, 1),
		ie(191, 0), ie(192, 1, 42, 0)), 40)
	want := BSS{BSSID: "02:00:00:00:00:01", SSID: "home", Channel: 44, Width: 80, Security: "WPA2/WPA3", Standard: "ac"}
	if !ok || b != want {
		t.Errorf("got %+v\nwant %+v", b, want)
	}
}

func TestSecurity(t *testing.T) {
	wpa := ie(221, 0, 0x50, 0xf2, 1, 1, 0)
	for want, f := range map[string][]byte{
		"open":     beacon(0),
		"WEP":      beacon(0x10),
		"WPA":      beacon(0x10, wpa),
		"WPA/WPA2": beacon(0x10, wpa, rsnWith(2)),
		"WPA2":     beacon(0x10, rsnWith(2)),
		"WPA3":     beacon(0x10, rsnWith(8)),
		"WPA2-EAP": beacon(0x10, rsnWith(1)),
		"OWE":      beacon(0x10, rsnWith(18)),
	} {
		if b, _ := ParseBeacon(f, 1); b.Security != want {
			t.Errorf("got %s, want %s", b.Security, want)
		}
	}
}

func TestSSIDCannotControlTheTerminal(t *testing.T) {
	b, _ := ParseBeacon(beacon(0, ie(0, []byte("a\x1b[2J\n\xffb")...)), 1)
	if b.SSID != "a\ufffd[2J\ufffd\ufffdb" {
		t.Errorf("%q", b.SSID)
	}
	if b, _ := ParseBeacon(beacon(0, ie(0, 0, 0, 0)), 1); b.SSID != "" {
		t.Errorf("a zeroed name should read as hidden, got %q", b.SSID)
	}
}

func FuzzParseBeacon(f *testing.F) {
	f.Add(beacon(0x10, rsnWith(2), ie(61, 1), ie(192)))
	f.Fuzz(func(t *testing.T, b []byte) { ParseBeacon(b, 1) })
}

func TestJoinable(t *testing.T) {
	element := func(group, pairwise, akm, caps byte) []byte {
		return ie(48, 1, 0, 0, 0x0f, 0xac, group, 1, 0, 0, 0x0f, 0xac, pairwise, 1, 0, 0, 0x0f, 0xac, akm, caps, 0)
	}
	for _, c := range []struct {
		name  string
		frame []byte
		want  error
	}{
		{"open", beacon(0, ie(0, 'x')), nil},
		{"WPA2", beacon(0x10, element(4, 4, 2, 0)), nil},
		{"WPA2 and WPA3", beacon(0x10, rsnWith(2, 8)), nil},
		{"WPA3", beacon(0x10, element(4, 4, 8, 0xc0)), ErrWPA3},
		{"WPA2 with mandatory protection", beacon(0x10, element(4, 4, 2, 0xc0)), ErrWPA3},
		{"TKIP for groups", beacon(0x10, element(2, 4, 2, 0)), ErrTKIP},
		{"enterprise", beacon(0x10, element(4, 4, 1, 0)), ErrEnterprise},
		{"WEP", beacon(0x10), ErrWEP},
		{"truncated", beacon(0x10, ie(48, 1, 0)), ErrTKIP},
	} {
		n, ok := ParseNetwork(c.frame, 1)
		if got := n.Joinable(); !ok || got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFast(t *testing.T) {
	ht := make([]byte, 26)
	ht[0], ht[2], ht[3], ht[4] = 0xef, 3|5<<2, 0xff, 0xff
	operation := make([]byte, 22)
	operation[0], operation[1] = 44, 1|1<<2
	vht := make([]byte, 12)
	le.PutUint32(vht, 1<<4|1<<5)
	le.PutUint16(vht[4:], 0xfffa)
	n := Network{Channel: 44, HT: ht, HTOperation: operation}
	check := func(what string, n Network, want Fast) {
		t.Helper()
		if f, ok := n.Fast(); !ok || f != want {
			t.Errorf("%s: %+v %v", what, f, ok)
		}
	}
	want := Fast{Width: 40, LDPC: true, ShortGuard: true, MCS: [2]uint16{0xff, 0xff}, Density: 5, Length: 3}
	check("802.11n", n, want)
	n.VHT, n.VHTOperation = vht, []byte{1, 42, 0, 0, 0}
	want.VHT, want.Width, want.MCS = true, 80, [2]uint16{0x3ff, 0x3ff}
	check("802.11ac", n, want)
	n.VHTOperation = []byte{0, 0, 0}
	want.Width = 40
	check("802.11ac at 40 MHz", n, want)
	n.Channel = 48 // the second channel cannot be above it
	want.Width, want.MCS = 20, [2]uint16{0x1ff, 0x1ff}
	check("bad second channel", n, want)
	n.Channel = 6
	want.VHT, want.MCS = false, [2]uint16{0xff, 0xff}
	check("2.4 GHz", n, want)
	if _, ok := (Network{Channel: 44}).Fast(); ok {
		t.Error("802.11a offers more than itself")
	}
}
