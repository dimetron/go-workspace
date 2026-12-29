package rtl8822b

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

// packet builds one RX descriptor with PHY status and a frame of n bytes.
func packet(n int, w0, w2 uint32, status []byte) []byte {
	b := make([]byte, rxDescSize+32+n)
	le.PutUint32(b, uint32(n)|4<<16|1<<26|w0)
	le.PutUint32(b[8:], w2)
	copy(b[rxDescSize:], status)
	for i := range n {
		b[rxDescSize+32+i] = byte(n)
	}
	for len(b)%8 != 0 {
		b = append(b, 0)
	}
	return b
}

func TestParseFrames(t *testing.T) {
	ofdm := []byte{1, 60, 70}
	b := slices.Concat(
		packet(30, 0, 0, ofdm),
		packet(41, 1<<14, 0, ofdm),      // bad checksum
		packet(16, 0, 1<<28, nil),       // firmware message
		packet(53, 0, 0, []byte{0, 55}), // CCK
	)
	var sizes, signals []int
	collect := func(f Frame) { sizes = append(sizes, len(f.Data)); signals = append(signals, f.Signal) }
	ParseFrames(b, collect)
	if !slices.Equal(sizes, []int{26, 49}) || !slices.Equal(signals, []int{-40, -55}) {
		t.Errorf("sizes %v signals %v", sizes, signals)
	}
}

func FuzzParseFrames(f *testing.F) {
	f.Add(packet(30, 0, 0, []byte{1, 60, 70}))
	f.Add(bytes.Repeat([]byte{0xff}, 100))
	f.Fuzz(func(t *testing.T, b []byte) {
		ParseFrames(b, func(fr Frame) {
			if len(fr.Data) == 0 {
				t.Error("empty frame")
			}
		})
	})
}

func TestDecodeEfuse(t *testing.T) {
	phys := bytes.Repeat([]byte{0xff}, efusePhysical)
	// One-byte header: block 1, words 0 and 2. Two-byte header: block 0x20
	// (logical 0x100), word 3.
	copy(phys, []byte{0x1a, 1, 2, 3, 4, 0x0f, 0x47, 5, 6})
	m, err := decodeEfuse(phys)
	if err != nil {
		t.Fatal(err)
	}
	if got := m[8:16]; !bytes.Equal(got, []byte{1, 2, 0xff, 0xff, 3, 4, 0xff, 0xff}) {
		t.Errorf("block 1 = % x", got)
	}
	if m[0x106] != 5 || m[0x107] != 6 {
		t.Errorf("block 0x20 word 3 = % x", m[0x106:0x108])
	}
	if _, err := decodeEfuse(bytes.Repeat([]byte{0xe0}, efusePhysical)); err != nil {
		t.Logf("repeated header: %v", err)
	}
	if _, err := decodeEfuse(append(bytes.Repeat([]byte{0x2f, 0xf0}, 1), phys[2:]...)); err == nil {
		t.Error("accepted a block outside the logical map")
	}
}

func TestParseFirmware(t *testing.T) {
	fw := make([]byte, fwHeaderSize+100+fwChecksum+200+fwChecksum)
	le.PutUint16(fw, 0x8822)
	le.PutUint32(fw[0x20:], 0x80200000)
	le.PutUint32(fw[0x24:], 100)
	le.PutUint32(fw[0x30:], 200)
	le.PutUint32(fw[0x3c:], 0x80000000)
	s, err := parseFirmware(fw)
	if err != nil || len(s) != 2 || s[0].addr != 0x200000 || len(s[0].data) != 108 || s[1].addr != 0 || len(s[1].data) != 208 {
		t.Fatalf("%v %+v", err, s)
	}
	le.PutUint32(fw[0x30:], 0xffffffff)
	for name, bad := range map[string][]byte{"huge section": fw, "short": fw[:10], "empty": nil} {
		if _, err := parseFirmware(bad); !errors.Is(err, ErrFirmware) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTxDescriptorChecksum(t *testing.T) {
	d := txDescriptor(0x1000, txDescSize, qselBeacon)
	var sum uint16
	for i := 0; i < 32; i += 2 {
		sum ^= le.Uint16(d[i:])
	}
	if len(d) != txDescSize || sum != 0 {
		t.Errorf("len %d, checksum residue %#x", len(d), sum)
	}
}

func TestTableConditions(t *testing.T) {
	const (
		ifRFE3   = 0x80000003
		elifRFE5 = 0x90000005
		orElse   = 0xa0000000
		endif    = 0xb0000000
		then     = 0x40000000
	)
	tbl := []uint32{1, 0, ifRFE3, 0, then, 0, 2, 0, elifRFE5, 0, then, 0, 3, 0, orElse, 0, 4, 0, endif, 0, 5, 0}
	for rfe, want := range map[uint32][]uint32{3: {1, 2, 5}, 5: {1, 3, 5}, 2: {1, 4, 5}} {
		var got []uint32
		variant{cut: 3, pkg: 15, intf: 2, rfe: rfe}.walk(tbl, func(a, _ uint32) { got = append(got, a) })
		if !slices.Equal(got, want) {
			t.Errorf("rfe %d: %v, want %v", rfe, got, want)
		}
	}
}

func TestEmbeddedTables(t *testing.T) {
	for i, want := range []int{250, 2984, 20302, 10178, 8904} {
		if got := len(table(i)); got != want {
			t.Errorf("table %d has %d words, want %d", i, got, want)
		}
	}
}

func tunings() (out []tuning) {
	for _, ch := range Channels() {
		for _, width := range []int{20, 40, 80} {
			if t := (tuning{ch, width}); t.valid() {
				out = append(out, t)
			}
		}
	}
	return out
}

func TestTuning(t *testing.T) {
	for in, want := range map[tuning][2]int{
		{44, 20}: {44, 0}, {44, 40}: {46, 2}, {48, 40}: {46, 1}, {36, 80}: {42, 4}, {40, 80}: {42, 2}, {44, 80}: {42, 1},
		{48, 80}: {42, 3}, {64, 80}: {58, 3}, {100, 80}: {106, 4}, {144, 80}: {138, 3}, {149, 40}: {151, 2}, {161, 80}: {155, 3},
	} {
		if c, p := in.centre(in.width), int(in.position()); c != want[0] || p != want[1] {
			t.Errorf("%v: centre %d position %d, want %v", in, c, p, want)
		}
	}
	if n := len(tunings()); n != 13+25+24+24 {
		t.Errorf("%d tunings", n)
	}
	for _, in := range tunings() {
		var v uint8
		switch ch := in.centre(in.width); {
		case ch >= 149:
			v = highBand[(ch-149)>>1]
		case ch >= 100:
			v = midBand[(ch-100)>>1]
		case ch >= 36:
			v = lowBand[(ch-36)>>1]
		}
		if v == 0xff {
			t.Errorf("%v has no band selection", in)
		}
	}
}

func TestPowerStaysWithinLimits(t *testing.T) {
	var cal pathPower
	for i := range cal {
		cal[i] = 40
	}
	// The steps between kinds of rates: OFDM and 20 MHz, then two streams.
	cal[11], cal[12], cal[32], cal[33], cal[38], cal[39] = 0x1e, 0x02, 0x12, 0x2f, 0x30, 0xd0
	for rfe, table := range powerTables {
		for _, tuned := range tunings() {
			base := [6]int{40, 38, 41, 43, 41, 43}
			band := 0
			if tuned.primary > 14 {
				band = 1
				base = map[int][6]int{20: {0, 42, 41, 40, 41, 40}, 40: {0, 42, 40, 42, 40, 42}, 80: {0, 42, 43, 40, 43, 40}}[tuned.width]
			}
			for path := range 2 {
				index, err := powerIndex(table, cal, path, tuned)
				if err != nil {
					t.Fatalf("front end %d, %v: %v", rfe, tuned, err)
				}
				for section := range base {
					if base[section] == 0 {
						continue
					}
					s := rateSections[section]
					for w := 0; w <= tuned.step(); w++ {
						limit, ok := table.limit[w][section][tuned.centre(20<<w)]
						if !ok {
							continue
						}
						for i := s.first; i < rateSections[section+1].first; i++ {
							if over := int(index[i]) - base[section] - (limit - table.byRate[band][0][s.base]); over > 0 {
								t.Errorf("front end %d, %v, rate %d is %d steps over the limit", rfe, tuned, i, over)
							}
							if index[i] < 10 {
								t.Errorf("front end %d, %v, rate %d has power %d", rfe, tuned, i, index[i])
							}
						}
					}
				}
			}
		}
	}
	clear(cal[:])
	if _, err := powerIndex(powerTables[3], cal, 0, tuning{44, 20}); err == nil {
		t.Error("accepted an adapter without calibration")
	}
}

func TestPowerGroup(t *testing.T) {
	for ch, want := range map[int]int{1: 0, 3: 1, 8: 2, 11: 3, 13: 4, 36: 0, 44: 1, 64: 3, 100: 4, 140: 9, 149: 10, 157: 11, 165: 12} {
		if got := powerGroup(ch); got != want {
			t.Errorf("channel %d: group %d, want %d", ch, got, want)
		}
	}
}

func TestAirDescriptor(t *testing.T) {
	f := make([]byte, 100)
	f[4] = 0xff
	le.PutUint16(f[22:], 0x123<<4)
	d := (&Chip{}).airDescriptor(f, Mode{Rate: Rate24M}, Speed{})
	if le.Uint32(d) != 100|48<<16|1<<24|1<<26 || le.Uint32(d[16:]) != 8 || le.Uint32(d[36:]) != 0x123<<12 || len(d) != 148 {
		t.Errorf("% x", d[:48])
	}
	if c := (&Chip{out: []uint8{1, 2, 3}}); c.Transmit(f, Mode{Rate: Rate24M}) == nil {
		t.Error("sent a frame with the transmitter off")
	}
	c := &Chip{tuned: tuning{44, 80}}
	d = c.airDescriptor(f, Mode{Adaptive: true, Aggregate: true}, Speed{VHT: true, LDPC: true, Density: 5, Aggregate: 31})
	var sum uint16
	for i := 0; i < 32; i += 2 {
		sum ^= le.Uint16(d[i:])
	}
	for at, want := range map[int]uint32{4: 9 << 16, 8: 1<<12 | 5<<20, 12: 31 << 17, 16: 0x3f, 20: 2<<5 | 1<<7} {
		if got := le.Uint32(d[at:]); got != want {
			t.Errorf("word %d is %#x, want %#x", at/4, got, want)
		}
	}
	if sum != 0 {
		t.Errorf("checksum residue %#x", sum)
	}
}
