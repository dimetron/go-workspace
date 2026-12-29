package rtl8822b

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// Rate is a transmit rate, in the chip's numbering.
type Rate uint8

// The 802.11a/g rates.
const (
	Rate6M Rate = iota + 4
	Rate9M
	Rate12M
	Rate18M
	Rate24M
	Rate36M
	Rate48M
	Rate54M
)

const (
	qselBestEffort = 0
	qselManagement = 18

	h2cCalibrate       = 0x0e
	mailMediaStatus    = 0x01
	mailRates          = 0x40
	mailSignal         = 0x42
	calibrationDone    = 0xabcde
	calibrationTimeout = 6 * time.Second

	regMAC, regBSSID = 0x0610, 0x0618
	regAID           = 0x06a8
	netTypeMask      = 0x30000
	netTypeLinked    = 2

	maxPower = 0x3f
	maxFrame = 2304 + 64
)

// pathPower is one antenna path's factory calibration (struct rtw_txpwr_idx).
type pathPower [42]byte

// rateCount is the number of rates with a power setting: 4 CCK, 8 OFDM, and
// with one and two streams 8 each of 802.11n and 10 each of 802.11ac.
const rateCount = 48

// rateSections says where each group of rates starts, and which rate the power
// tables are relative to.
var rateSections = [7]struct{ first, base int }{{0, 3}, {4, 11}, {12, 19}, {20, 27}, {28, 35}, {38, 45}, {rateCount, 0}}

// powerTable holds the power by rate, by band and path, and the limits by
// width, group of rates and channel.
type powerTable struct {
	byRate [2][2][rateCount]int
	limit  [3][6]map[int]int
}

// link is the state that Transmit needs. It has its own lock, because
// Transmit runs next to register access.
type link struct {
	mu    sync.Mutex
	on    bool
	speed Speed
}

// Speed is what an access point and this radio can do together.
type Speed struct {
	VHT        bool   // 802.11ac, otherwise 802.11n
	ShortGuard bool   // the shorter guard interval
	LDPC       bool   // the better error correction
	Rates      uint32 // bit n is the chip's rate n; for 802.11ac, rates from bit 12 on are its own
	Density    uint8  // the least time between frames of an aggregate, as in the HT element
	Aggregate  uint8  // most frames in an aggregate, in pairs
}

func (l *link) stop() {
	l.mu.Lock()
	l.on = false
	l.mu.Unlock()
}

// ErrPaused is returned when a frame is sent before Enable or after Disable.
var ErrPaused = errors.New("rtl8822b: transmitter is off")

// powerGroup returns the calibration group of a channel.
func powerGroup(channel int) int {
	for i, last := range []int{2, 5, 8, 11, 14, 42, 50, 58, 64, 106, 114, 122, 130, 138, 144, 155, 161, 171, 177} {
		if channel <= last {
			if i < 5 {
				return i
			}
			return i - 5
		}
	}
	return 13
}

// powerIndex returns the gain setting of each rate on one path. It applies the
// lowest limit of all regions, since the driver does not know where it is
// (rtw_phy_get_tx_power_index with RTW_REGD_WW).
func powerIndex(t powerTable, cal pathPower, path int, tuned tuning) ([rateCount]uint32, error) {
	var out [rateCount]uint32
	low := func(i int) int { return int(int8(cal[i]<<4) >> 4) }
	high := func(i int) int { return int(int8(cal[i]) >> 4) }
	bad := fmt.Errorf("no transmit power calibration for channel %d with %d MHz", tuned.primary, tuned.width)

	// The power of the best rate of each section, before limits.
	centre, band := tuned.centre(tuned.width), 0
	group := powerGroup(centre)
	var base [6]int
	if centre <= 14 {
		wide := int(cal[6+min(group, 4)])
		one := wide + high(11)
		two := one + low(12)
		base = [6]int{int(cal[group]), wide + low(11), one, two, one, two}
		if base[0] == 0 || wide == 0 {
			return out, bad
		}
	} else {
		band = 1
		wide := int(cal[18+group])
		one := wide
		two := one + high(33)
		switch tuned.width {
		case 20:
			one = wide + high(32)
			two = one + low(33)
		case 80:
			one = (wide+int(cal[18+min(group+1, 13)]))/2 + high(38)
			two = one + high(39)
		}
		base = [6]int{0, wide + low(32), one, two, one, two}
		if wide == 0 {
			return out, bad
		}
	}
	for section := range base {
		if section == 0 && band == 1 {
			continue // there is no CCK at 5 GHz
		}
		if base[section] <= 0 || base[section] > maxPower {
			return out, bad
		}
		widest := tuned.step()
		if section < 2 {
			widest = 0
		} else if section < 4 {
			widest = min(widest, 1)
		}
		limit := maxPower
		for w := 0; w <= widest; w++ {
			l, ok := t.limit[w][section][tuned.centre(20<<w)]
			if !ok {
				return out, bad
			}
			limit = min(limit, l)
		}
		s := rateSections[section]
		for i := s.first; i < rateSections[section+1].first; i++ {
			// Both tables are relative to the power of the section's base rate.
			offset := min(t.byRate[band][path][i]-t.byRate[band][path][s.base], limit-t.byRate[band][0][s.base])
			out[i] = uint32(min(max(base[section]+offset, 0), maxPower))
		}
	}
	return out, nil
}

func (c *Chip) setPower() error {
	for path, reg := range []uint32{0x1d00, 0x1d80} {
		index, err := powerIndex(powerTables[c.rfe], c.power[path], path, c.tuned)
		if err != nil {
			return err
		}
		for i := 0; i < len(index); i += 4 {
			at := reg + uint32(i)
			if i >= rateSections[4].first {
				at += 16 // the rates of radios with more antennas are between
			}
			c.write32(at, index[i]|index[i+1]<<8|index[i+2]<<16|index[i+3]<<24)
		}
	}
	return c.err
}

// calibrate has the firmware balance the transmitter for the channel.
func (c *Chip) calibrate() {
	c.command(h2cCalibrate, 1, 0)
	deadline := time.Now().Add(calibrationTimeout)
	for c.err == nil && c.readRF(0, RF_DTXLOK) != calibrationDone {
		if time.Now().After(deadline) {
			c.fail("transmitter calibration did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.writeRF(0, RF_DTXLOK, rfMask, 0)
}

func (c *Chip) writeAddress(reg uint32, a [6]byte) {
	for i, b := range a {
		c.write8(reg+uint32(i), uint32(b))
	}
}

// Enable turns the transmitter on for the tuned channel, and limits reception
// to one access point.
func (c *Chip) Enable(bssid [6]byte) error {
	channel := int(c.channel.Load())
	if channel == 0 {
		return errors.New("rtl8822b: no channel is set")
	}
	c.writeAddress(regMAC, c.mac)
	c.writeAddress(regBSSID, bssid)
	if err := c.setPower(); err != nil {
		return err
	}
	c.calibrate()

	// Contention: DIFS, and 15 to 1023 slots. Response rates: basic ones.
	sifs, rates := uint32(16), uint32(0x150)
	if channel <= 14 {
		sifs, rates = 10, 0x15f
	}
	for _, reg := range []uint32{REG_EDCA_VO_PARAM, REG_EDCA_VI_PARAM, REG_EDCA_BE_PARAM, REG_EDCA_BK_PARAM} {
		c.write32(reg, 10<<12|4<<8|(2*9+sifs))
	}
	c.write16(REG_RRSR, rates)
	c.set32(REG_RCR, BIT_CBSSID_DATA|BIT_CBSSID_BCN)
	c.write16(REG_TXPAUSE, 0)
	if c.err != nil {
		return fmt.Errorf("rtl8822b: start transmitter: %w", c.err)
	}
	c.link.mu.Lock()
	c.link.on = true
	c.link.mu.Unlock()
	return nil
}

// Associated stores the association ID that the access point assigned.
func (c *Chip) Associated(aid uint16) error {
	c.mask32(REG_CR, netTypeMask, netTypeLinked)
	c.mask32(regAID, 0x7ff, uint32(aid))
	return c.err
}

// Adapt has the firmware choose from the fast rates that s allows, for frames
// that are sent with Adaptive. Call it after Associated.
func (c *Chip) Adapt(s Speed, signal int) error {
	b2i := func(b bool) uint32 {
		if b {
			return 1
		}
		return 0
	}
	const connected, noPowerTraining = 1 << 8, 1 << 30
	c.mailbox(mailMediaStatus|connected, 0)
	c.mailbox(mailRates|c.rateTable(s)<<16|b2i(s.ShortGuard)<<23|uint32(c.tuned.step())<<24|
		b2i(s.LDPC)<<26|b2i(s.VHT)<<28|noPowerTraining, s.Rates)
	c.Signal(signal)
	c.link.mu.Lock()
	c.link.speed = s
	c.link.mu.Unlock()
	return c.err
}

// rateTable names the firmware's list of rates to fall back to.
func (c *Chip) rateTable(s Speed) uint32 {
	switch {
	case s.VHT:
		return 9
	case c.tuned.primary > 14:
		return 4
	}
	return 2
}

// Signal tells the firmware the average strength of the access point, in dBm.
func (c *Chip) Signal(dBm int) error {
	c.mailbox(mailSignal|uint32(min(max(dBm+100, 0), 100))<<24, 0)
	return c.err
}

// Disable stops the transmitter.
func (c *Chip) Disable() error {
	c.link.stop()
	c.link.mu.Lock()
	adapted := c.link.speed.Rates != 0
	c.link.speed = Speed{}
	c.link.mu.Unlock()
	if adapted {
		c.mailbox(mailMediaStatus, 0)
	}
	c.write16(REG_TXPAUSE, 0xffff)
	c.mask32(REG_CR, netTypeMask, 0)
	c.clr32(REG_RCR, BIT_CBSSID_DATA|BIT_CBSSID_BCN)
	return c.err
}

// Mode says how to send a frame.
type Mode struct {
	Management bool // use the queue for management frames
	Rate       Rate
	Adaptive   bool // let the firmware choose the rate; needs Adapt
	Aggregate  bool // may share a transmission; needs the access point's consent
}

// airDescriptor builds the header of a frame for the air.
func (c *Chip) airDescriptor(frame []byte, m Mode, s Speed) []byte {
	const (
		group, last     = 1 << 24, 1 << 26
		noQueueSequence = 1 << 31
		useRate         = 1 << 8
		hardwareSeq     = 1 << 15
		rateID          = 6 << 16
		aggregate       = 1 << 12
		ldpc            = 1 << 7
		bestHT, bestVHT = 0x1b, 0x3f
	)
	d := make([]byte, txDescSize, txDescSize+len(frame))
	w0 := uint32(len(frame)) | txDescSize<<16 | last
	if frame[4]&1 != 0 {
		w0 |= group
	}
	w1, w3, w4 := uint32(qselBestEffort<<8|rateID), uint32(useRate), uint32(m.Rate)
	if m.Management {
		w0 |= noQueueSequence
		w1 = qselManagement<<8 | rateID
		le.PutUint32(d[32:], hardwareSeq)
	} else {
		le.PutUint32(d[36:], uint32(le.Uint16(frame[22:]))>>4<<12)
	}
	if m.Adaptive {
		w1, w3, w4 = qselBestEffort<<8|c.rateTable(s)<<16, 0, bestHT
		if s.VHT {
			w4 = bestVHT
		}
		w5 := uint32(c.tuned.step()) << 5
		if s.LDPC {
			w5 |= ldpc
		}
		le.PutUint32(d[20:], w5)
		if m.Aggregate {
			le.PutUint32(d[8:], aggregate|uint32(s.Density)<<20)
			w3 = uint32(s.Aggregate) << 17
		}
	}
	le.PutUint32(d[0:], w0)
	le.PutUint32(d[4:], w1)
	le.PutUint32(d[12:], w3)
	le.PutUint32(d[16:], w4)
	var sum uint16
	for i := 0; i < 32; i += 2 {
		sum ^= le.Uint16(d[i:])
	}
	le.PutUint16(d[28:], sum)
	return append(d, frame...)
}

// Transmit sends one 802.11 frame, without its checksum. The chip waits for a
// free channel and repeats the frame until it is acknowledged.
func (c *Chip) Transmit(frame []byte, m Mode) error {
	const header, packet = 24, 512 // USB 2.0 bulk packet
	if len(frame) < header || len(frame) > maxFrame || m.Rate > Rate54M {
		return fmt.Errorf("rtl8822b: cannot send a frame of %d bytes at rate %d", len(frame), m.Rate)
	}
	ep := c.out[2]
	if m.Management {
		ep = c.out[0]
	}
	c.link.mu.Lock()
	defer c.link.mu.Unlock()
	if !c.link.on {
		return ErrPaused
	}
	if m.Adaptive && c.link.speed.Rates == 0 {
		return errors.New("rtl8822b: the rates are not known yet")
	}
	b := c.airDescriptor(frame, m, c.link.speed)
	_, err := c.dev.Bulk(ep, b, ioTimeout)
	if err == nil && len(b)%packet == 0 {
		_, err = c.dev.Bulk(ep, nil, ioTimeout) // marks the end of the transfer
	}
	if err != nil {
		return fmt.Errorf("transmit: %w", err)
	}
	return nil
}
