package rtl8822b

import (
	_ "embed"
	"fmt"
	"time"
)

//go:embed tables.bin
var tableData []byte

// table returns the n-th packed table: mac, bb, agc, rf_a, rf_b.
func table(n int) []uint32 {
	b := tableData
	for ; n > 0; n-- {
		b = b[4+4*le.Uint32(b):]
	}
	t := make([]uint32, le.Uint32(b))
	for i := range t {
		t[i] = le.Uint32(b[4+4*i:])
	}
	return t
}

// variant identifies the chip version for conditional table entries.
type variant struct{ cut, pkg, intf, rfe uint32 }

func (v variant) matches(cond uint32) bool {
	differs := func(field, have uint32) bool { return field != 0 && field != have }
	return !differs(cond>>24&0xf, v.cut) && !differs(cond>>12&0xf, v.pkg) &&
		!differs(cond>>8&0xf, v.intf) && cond&0xff == v.rfe
}

// walk calls f for each address and value pair of t that applies to v. The
// table has inline if, else-if, else and end-if markers in the top bits.
func (v variant) walk(t []uint32, f func(addr, val uint32)) {
	const (
		pos, neg    = 1 << 31, 1 << 30
		branchElse  = 2
		branchEndif = 3
	)
	var cond uint32
	matched, done := true, false
	for i := 0; i+1 < len(t); i += 2 {
		w := t[i]
		switch {
		case w&pos != 0:
			switch w >> 28 & 3 {
			case branchEndif:
				matched, done = true, false
			case branchElse:
				matched = !done
			default:
				cond = w
			}
		case w&neg != 0:
			matched = !done && v.matches(cond)
			done = done || matched
		case matched:
			f(w, t[i+1])
		}
	}
}

func (c *Chip) loadTables() {
	v := variant{cut: c.cut, pkg: 15, intf: 1 << 1, rfe: c.rfe}
	if v.cut == 0 {
		v.cut = 15
	}
	v.walk(table(0), func(a, d uint32) { c.write8(a, d) })
	bbDelay := map[uint32]time.Duration{0xfe: 50 * time.Millisecond, 0xfd: 5 * time.Millisecond,
		0xfc: time.Millisecond, 0xfb: 50 * time.Microsecond, 0xfa: 5 * time.Microsecond, 0xf9: time.Microsecond}
	v.walk(table(1), func(a, d uint32) {
		if t, ok := bbDelay[a]; ok {
			time.Sleep(t)
			return
		}
		c.write32(a, d)
	})
	v.walk(table(2), func(a, d uint32) { c.write32(a, d) })
	for path := range 2 {
		v.walk(table(3+path), func(a, d uint32) {
			switch a {
			case 0xffe:
				time.Sleep(50 * time.Millisecond)
			case 0xfe:
				time.Sleep(100 * time.Microsecond)
			default:
				c.writeRF(path, a, rfMask, d)
			}
		})
	}
}

const (
	low16     = 0xffff
	byte1     = 0xff00
	bothPaths = 0x33 // antennas A and B, for both halves of a path register
)

func (c *Chip) initPHY() error {
	c.set8(REG_SYS_FUNC_EN, BIT_FEN_BB_RSTB|BIT_FEN_BB_GLB_RST)
	c.set8(REG_RF_CTRL, BIT_RF_EN|BIT_RF_RSTB|BIT_RF_SDM_RSTB)
	c.set32(REG_WLRF1, BIT_WLRF1_BBRF_EN)
	c.clr32(REG_RXPSEL, BIT_RX_PSEL_RST)
	c.loadTables()
	c.mask32(0x24, 0x7e000000, c.xtal&0x3f)
	c.mask32(0x28, 0x7e, c.xtal&0x3f)
	c.set32(REG_RXPSEL, BIT_RX_PSEL_RST)
	c.initPaths()

	// RF front end pins (rtw8822b_phy_rfe_init).
	c.mask32(0x64, 3<<28, 3)
	c.mask32(0x4c, 3<<25, 0)
	c.mask32(0x40, 1<<2, 1)
	c.mask32(0x1990, 0x3f, 0x30)
	c.mask32(0x1990, 3<<10, 3)
	c.mask32(0x974, 0x3f, 0x3f)
	c.mask32(0x974, 3<<10, 3)
	return c.err
}

// initPaths is rtw8822b_config_trx_mode for two antennas.
func (c *Chip) initPaths() {
	c.mask32(REG_AGCTR_A, low16, 0x3231)
	c.mask32(REG_AGCTR_B, low16, 0x3231)
	c.mask32(REG_CDDTXP, 3<<18, 3)
	c.mask32(REG_TXPSEL, 3<<28, 1)
	c.mask32(REG_TXPSEL, 1<<30, 1)
	c.mask32(REG_CDDTXP, 0xfff00000, 0x001)
	c.mask32(REG_ADCINI, 0xf0000000, 0x8)
	c.mask32(REG_TXPSEL1, 0xfff0, 0x43)
	c.mask32(REG_TXPSEL, 0xff, bothPaths)
	c.mask32(REG_RXDESC, 1<<22, 0)
	c.mask32(REG_RXDESC, 1<<18, 0)
	c.mask32(REG_ADCINI, 0x0f000000, 0)
	c.mask32(REG_RXPSEL, 0xff, bothPaths)
	c.mask32(REG_ANTWT, 1<<16, 1)
	c.mask32(REG_HTSTFWT, 1<<28, 1)
	c.mask32(REG_MRC, 1<<23, 1)

	for try := 0; ; try++ {
		c.writeRF(0, RF_LUTWE, rfMask, 0x80000)
		c.writeRF(0, RF_LUTWA, rfMask, 0x00001)
		if c.err != nil || c.readRF(0, RF_LUTWA) == 1 {
			break
		}
		if try == 100 {
			c.fail("RF mode table is not writable")
		}
	}
	c.writeRF(0, RF_LUTWE, rfMask, 0x80000)
	c.writeRF(0, RF_LUTWA, rfMask, 0x00001)
	c.writeRF(0, RF_LUTWD1, rfMask, 0x00034)
	c.writeRF(0, RF_LUTWD0, rfMask, 0x4080c)
	c.writeRF(0, RF_LUTWE, rfMask, 0)
	c.writeRF(0, RF_LUTWE, rfMask, 0)
	c.toggleGain()
	c.setCCA(1)
	c.setFrontEnd(1)
}

// takeAntenna gives WiFi the antenna switch, which is shared with Bluetooth
// on other boards. It is the wifi_only path of rtw_coex_init_hw_config.
func (c *Chip) takeAntenna() error {
	c.write8(REG_RFE_CTRL_E, 0xff)
	c.mask8(REG_RFESEL_CTRL+1, 0x3, 0)
	c.mask8(REG_RFE_INV16, BIT_RFE_BUF_EN, 0)
	c.maskLTE(LTE_COEX_CTRL, BIT_LTE_COEX_EN, 0)
	c.maskLTE(LTE_WL_TRX_CTRL, low16, 0xffff)
	c.maskLTE(LTE_BT_TRX_CTRL, low16, 0xffff)

	c.set8(REG_QUEUE_CTRL, BIT_PTA_WL_TX_EN)
	c.clr8(REG_QUEUE_CTRL, BIT_PTA_EDCCA_EN)
	c.set16(REG_BT_COEX_V2, BIT_GNT_BT_POLARITY)

	const grantLow, grantHigh = 1, 3
	c.maskLTE(LTE_COEX_CTRL, 0xc000, grantLow) // Bluetooth
	c.maskLTE(LTE_COEX_CTRL, 0x0c00, grantLow)
	c.maskLTE(LTE_COEX_CTRL, 0x3000, grantHigh) // WiFi
	c.maskLTE(LTE_COEX_CTRL, 0x0300, grantHigh)
	c.set8(REG_SYS_SDIO_CTRL+3, BIT_LTE_MUX_CTRL_PATH>>24)

	c.mask8(REG_LED_CFG+2, BIT_DPDT_SEL_EN>>16, 0)
	c.mask8(REG_LED_CFG+3, BIT_DPDT_WL_SEL>>24, 1)
	c.mask8(REG_RFE_CTRL8, BIT_MASK_RFE_SEL89, 0x77)
	c.mask8(REG_RFE_INV8, BIT_MASK_RFE_INV89, 0x2)
	c.write32(REG_BT_COEX_TABLE0, 0x55555555)
	c.write32(REG_BT_COEX_TABLE1, 0x55555555)
	c.write32(REG_BT_COEX_BRK_TABLE, 0xf0ffffff)
	return c.err
}

// Channels lists the 20 MHz channels that the radio can tune to.
func Channels() []int {
	var out []int
	for ch := 1; ch <= 13; ch++ {
		out = append(out, ch)
	}
	for _, r := range [][2]int{{36, 64}, {100, 144}, {149, 165}} {
		for ch := r[0]; ch <= r[1]; ch += 4 {
			out = append(out, ch)
		}
	}
	return out
}

func supported(ch int) bool {
	for _, c := range Channels() {
		if c == ch {
			return true
		}
	}
	return false
}

// tuning is a channel of 20, 40 or 80 MHz. Beacons and old rates use only its
// primary 20 MHz.
type tuning struct{ primary, width int }

// centre returns the number of the channel in the middle of the 20, 40 or
// 80 MHz block that contains the primary channel.
func (t tuning) centre(width int) int {
	if width == 20 {
		return t.primary
	}
	first := 36
	if t.primary >= 149 {
		first = 149
	} else if t.primary >= 100 {
		first = 100
	}
	size := width / 5 // channel numbers are 5 MHz apart
	return t.primary - (t.primary-first)%size + size/2 - 2
}

// step returns the number of doublings from 20 MHz, which is how the chip
// and the power tables name a width.
func (t tuning) step() int { return t.width / 40 }

// position says where in the block the primary channel is (enum rtw_sc_offset).
func (t tuning) position() uint32 {
	return map[int]uint32{0: 0, 2: 1, -2: 2, 6: 3, -6: 4}[t.primary-t.centre(t.width)]
}

func (t tuning) valid() bool {
	switch {
	case !supported(t.primary):
		return false
	case t.width == 20:
		return true
	case t.width != 40 && t.width != 80 || t.primary <= 14 || t.primary == 165:
		return false
	}
	return true
}

// SetChannel tunes to a 20 MHz channel.
func (c *Chip) SetChannel(channel int) error { return c.Tune(channel, 20) }

// Tune tunes to a channel that is 20, 40 or 80 MHz wide.
func (c *Chip) Tune(primary, width int) error {
	t := tuning{primary, width}
	if !t.valid() {
		return fmt.Errorf("unsupported channel %d with %d MHz", primary, width)
	}
	c.tuned = t
	centre := t.centre(width)
	c.setBaseband(centre)
	c.setWidth(t)
	c.setChannelMAC(t)
	c.setRF(centre, t.step())

	// Receive filters: ACBB0, ACBBRXFIR and TXDFIR by width.
	filter := [3][3]uint32{{2, 2, 1}, {1, 0, 0}, {2, 1, 0}}[t.step()]
	c.mask32(REG_ACBB0, 3<<28, filter[0])
	c.mask32(REG_ACBBRXFIR, 3<<28, filter[1])
	c.maskBoth(REG_TXDFIR, 1<<31, filter[2])
	c.toggleGain()
	c.setCCA(centre)
	c.setFrontEnd(centre)
	if c.err != nil {
		return fmt.Errorf("channel %d: %w", primary, c.err)
	}
	c.channel.Store(int32(primary))
	return nil
}

// setWidth is the second half of rtw8822b_set_channel_bb.
func (c *Chip) setWidth(t tuning) {
	keep := [3]uint32{0xFFCFFC00, 0xFF3FF300, 0xFCEFCF00}[t.step()]
	if t.width == 40 {
		c.mask32(REG_RXSB, 1<<4, t.position()&1)
	}
	c.write32(REG_ADCCLK, c.read32(REG_ADCCLK)&keep|t.position()<<2|uint32(t.step()))
	c.mask32(REG_ADC160, 1<<30, 1)
	if t.width == 80 && c.rfe != 5 {
		c.mask32(REG_L1PKWT, 0xf000, 6)
		c.mask32(REG_ADC40, 1<<10, 1)
	}
}

func (c *Chip) setBaseband(ch int) {
	if ch <= 14 {
		c.mask32(REG_RXPSEL, 1<<28, 1)
		c.mask32(REG_CCK_CHECK, 1<<7, 0)
		c.mask32(REG_ENTXCCK, 1<<18, 0)
		c.mask32(REG_RXCCAMSK, 0xFC00, 15)
		c.mask32(REG_ACGG2TBL, 0x1f, 0)
		c.mask32(REG_CLKTRK, 0x1ffe0000, 0x96a)
		c.write32(REG_TXSF2, 0x384f6577)
		c.mask32(REG_TXSF6, low16, 0x1525)
		c.mask32(REG_RFEINV, 0x300, 2)
	} else {
		c.mask32(REG_ENTXCCK, 1<<18, 1)
		c.mask32(REG_CCK_CHECK, 1<<7, 1)
		c.mask32(REG_RXPSEL, 1<<28, 0)
		c.mask32(REG_RXCCAMSK, 0xFC00, 34)
		gain, clock := uint32(3), uint32(0x412)
		switch {
		case ch <= 48:
			gain, clock = 1, 0x494
		case ch <= 64:
			gain, clock = 1, 0x453
		case ch <= 116:
			gain, clock = 2, 0x452
		case ch <= 144:
			gain = 2
		}
		c.mask32(REG_ACGG2TBL, 0x1f, gain)
		c.mask32(REG_CLKTRK, 0x1ffe0000, clock)
		c.mask32(REG_RFEINV, 0x300, 1)
	}
}

func (c *Chip) setChannelMAC(t tuning) {
	half := uint32(0) // which 40 MHz of 80 have the primary channel
	if t.width == 80 {
		half = 10 - t.position()&1
	}
	c.write8(REG_DATA_SC, half<<4|t.position())
	c.mask32(REG_WMAC_TRXPTCL_CTL, BIT_RFMOD, uint32(t.step()))
	c.clr32(REG_AFE_CTRL1, BIT_MAC_CLK_SEL)
	c.write8(REG_USTIME_TSF, MAC_CLK_SPEED)
	c.write8(REG_USTIME_EDCA, MAC_CLK_SPEED)
	if t.primary > 14 {
		c.set8(REG_CCK_CHECK, BIT_CHECK_CCK_EN)
	} else {
		c.clr8(REG_CCK_CHECK, BIT_CHECK_CCK_EN)
	}
}

// Synthesizer band selection by channel, from rtw8822b.c.
var (
	lowBand = [15]uint8{0x7, 0x6, 0x6, 0x5, 0x0, 0x0, 0x7, 0xff, 0x6, 0x5, 0x0, 0x0, 0x7, 0x6, 0x6}
	midBand = [23]uint8{0x6, 0x5, 0x0, 0x0, 0x7, 0x6, 0x6, 0xff, 0x0, 0x0, 0x7, 0x6, 0x6, 0x5, 0x0,
		0xff, 0x7, 0x6, 0x6, 0x5, 0x0, 0x0, 0x7}
	highBand = [15]uint8{0x5, 0x5, 0x0, 0x7, 0x7, 0x6, 0x5, 0xff, 0x0, 0x7, 0x7, 0x6, 0x5, 0x5, 0x0}
)

func (c *Chip) setRF(ch, width int) {
	const (
		band5G     = 1<<16 | 1<<8
		bandMask   = 1<<16 | 1<<9 | 1<<8
		rfsiMask   = 1<<18 | 1<<17
		widthMask  = 1<<11 | 1<<10
		channelReg = 0x18
	)
	widthBits := [3]uint32{1<<11 | 1<<10, 1 << 11, 1 << 10}[width]
	r18 := c.readRF(0, channelReg)&^(bandMask|0xff|rfsiMask|widthMask) | widthBits | uint32(ch)
	var sel uint8
	switch {
	case ch > 144:
		r18 |= 1 << 18
		sel = highBand[(ch-149)>>1]
	case ch >= 100:
		r18 |= 1 << 17
		sel = midBand[(ch-100)>>1]
	case ch >= 36:
		sel = lowBand[(ch-36)>>1]
	}
	if ch > 14 {
		r18 |= band5G
	}
	c.writeRF(0, RF_MALSEL, 7<<15, uint32(sel))
	var is144 uint32
	if ch == 144 {
		is144 = 1
	}
	c.writeRF(0, RF_LUTDBG, 1<<18, is144)
	c.writeRF(0, channelReg, rfMask, r18)
	c.writeRF(1, channelReg, rfMask, r18)
	c.writeRF(0, RF_XTALX2, 1<<19, 0)
	c.writeRF(0, RF_XTALX2, 1<<19, 1)
}

// toggleGain rewrites the initial gain so that the AGC picks up new settings.
func (c *Chip) toggleGain() {
	igi := c.field(REG_RXIGI_A, 0x7f)
	for _, r := range []uint32{REG_RXIGI_A, REG_RXIGI_B} {
		c.mask32(r, 0x7f, igi-2)
		c.mask32(r, 0x7f, igi)
	}
	c.mask32(REG_RXPSEL, 0xff, 0)
	c.mask32(REG_RXPSEL, 0xff, bothPaths)
}

// setCCA sets the clear channel assessment thresholds for two receive paths
// at the tuned width. Board type 2 has an external 5 GHz amplifier; 3 and 5 have none.
func (c *Chip) setCCA(ch int) {
	const cutB = 1
	r82c, r830, r838 := uint32(0x75da8010), uint32(0x97A0EAAC), uint32(0x86666341)
	switch external := c.rfe == 2; {
	case external && ch <= 14:
		r82c, r830, r838 = 0x75C97010, 0x79A0EAAC, 0x87746341
	case external:
		r82c, r830, r838 = 0x75B76010, 0x79a0eaaa, 0x87766431
		if c.cut != cutB {
			defer c.write32(REG_L1WT, 0x9194b2b9)
		}
	case ch > 14:
		r830, r838 = 0x79a0eaaa, 0x86666361
		if c.rfe == 5 || c.cut == cutB && c.tuned.width == 40 {
			r830 = 0x79a0ea28
		}
	}
	c.write32(REG_CCASEL, r82c)
	c.write32(REG_PDMFTH, r830)
	c.write32(REG_CCA2ND, r838)
	if c.tuned.width == 20 && ch >= 52 && ch <= 144 {
		c.mask32(REG_CCA2ND, 0xf0, 4)
	}
}

// setFrontEnd routes the RF switch and amplifier pins for the band.
func (c *Chip) setFrontEnd(ch int) {
	low := ch <= 14
	if c.rfe == 2 {
		if low {
			c.maskBoth(REG_RFESEL0, 0xffffff, 0x705770)
			c.maskBoth(REG_RFESEL8, byte1, 0x57)
			c.maskBoth(REG_RFECTL, 1<<4, 0)
		} else {
			c.maskBoth(REG_RFESEL0, 0xffffff, 0x177517)
			c.maskBoth(REG_RFESEL8, byte1, 0x75)
			c.maskBoth(REG_RFECTL, 1<<5, 0)
		}
		c.maskBoth(REG_RFEINV, 3<<10|0x3f, 0)
		c.maskBoth(REG_TRSW, low16, 0xa501)
		return
	}
	if low {
		c.maskBoth(REG_RFESEL0, 0xffffff, 0x745774)
		c.maskBoth(REG_RFESEL8, byte1, 0x57)
	} else {
		c.maskBoth(REG_RFESEL0, 0xffffff, 0x477547)
		c.maskBoth(REG_RFESEL8, byte1, 0x75)
	}
	c.maskBoth(REG_RFEINV, 3<<10|0x3f, 0)
	if low {
		c.maskBoth(REG_TRSW, low16, 0xa501)
	} else {
		c.maskBoth(REG_TRSW, low16, 0xa5a5)
	}
}
