package rtl8822b

import (
	"fmt"
	"time"
)

const (
	txDescSize = 48
	pageShift  = 7 // TX FIFO pages are 128 bytes
	txFIFO     = 262144
	rxFIFO     = 24576

	// Reserved TX FIFO pages, from the top down: firmware buffer, H2C queue,
	// H2C static and extra info, driver.
	pagesFirmware = 4
	pagesH2CQ     = 8
	pagesStatic   = 8
	pagesExtra    = 24
	pagesDriver   = 8

	txPages       = txFIFO >> pageShift
	pageFirmware  = txPages - pagesFirmware
	pageH2CQ      = pageFirmware - pagesH2CQ
	rsvdBoundary  = pageH2CQ - pagesStatic - pagesExtra - pagesDriver
	qselBeacon    = 16
	qselH2C       = 19
	dmaLow        = 1
	dmaNormal     = 2
	dmaHigh       = 3
	alreadyOff    = 0xea
	rpwmAddr      = 0xfe58
	fwHeaderSize  = 64
	fwChecksum    = 8
	fwChunk       = 0x1000
	c2hBuffer     = 256
	phyStatusSize = 4 // in units of 8 bytes
)

type powerOp uint8

const (
	opWrite powerOp = iota
	opPoll
	opDelay
)

type powerStep struct {
	op    powerOp
	cuts  uint16 // chip versions that need the step, bit 0 for cut A
	addr  uint32 // or milliseconds for opDelay
	mask  uint32
	value uint32
}

func (c *Chip) runSteps(steps []powerStep) {
	for _, s := range steps {
		if s.cuts>>c.cut&1 == 0 {
			continue
		}
		switch s.op {
		case opWrite:
			c.write8(s.addr, c.read8(s.addr)&^s.mask|s.value&s.mask)
		case opPoll:
			c.poll("power sequence", s.addr, 1, s.mask, s.value&s.mask)
		case opDelay:
			time.Sleep(time.Duration(s.addr) * time.Millisecond)
		}
	}
}

func (c *Chip) preSystemConfig() {
	c.write8(REG_RSV_CTRL, 0)
	c.set32(REG_PAD_CTRL1, BIT_PAPE_WLBT_SEL|BIT_LNAON_WLBT_SEL)
	c.clr32(REG_LED_CFG, BIT_PAPE_SEL_EN|BIT_LNAON_SEL_EN)
	c.set32(REG_GPIO_MUXCFG, BIT_WLRFE_4_5_EN)
	// Disable baseband and RF.
	c.clr8(REG_SYS_FUNC_EN, BIT_FEN_BB_RSTB|BIT_FEN_BB_GLB_RST)
	c.clr8(REG_RF_CTRL, BIT_RF_SDM_RSTB|BIT_RF_RSTB|BIT_RF_EN)
	c.clr32(REG_WLRF1, BIT_WLRF1_BBRF_EN)
}

func (c *Chip) isOn() bool {
	return c.read8(REG_CR) != alreadyOff && c.read8(REG_SYS_STATUS1+1)&1 == 0
}

func (c *Chip) powerOff() {
	// A running firmware must be told to leave its sleep states first.
	rpwm := c.read8(rpwmAddr)
	if c.read16(REG_MCUFW_CTRL) == 0xC078 {
		c.write8(rpwmAddr, (rpwm^BIT_RPWM_TOGGLE)&BIT_RPWM_TOGGLE)
	}
	if c.isOn() {
		c.runSteps(powerOffSteps)
	}
}

func (c *Chip) powerOn() error {
	c.preSystemConfig()
	if c.isOn() {
		c.powerOff()
		c.preSystemConfig()
	}
	c.runSteps(powerOnSteps)
	c.clr8(REG_SYS_STATUS1+1, 1)

	c.set32(REG_CPU_DMEM_CON, BIT_WL_PLATFORM_RST|BIT_DDMA_EN)
	c.set8(REG_SYS_FUNC_EN+1, 0xDC)
	c.write8(REG_CR_EXT+3, c.read8(REG_CR_EXT+3)&0xF0|0x0C)
	if v := c.read32(REG_MCUFW_CTRL); v&BIT_BOOT_FSPI_EN != 0 {
		c.write32(REG_MCUFW_CTRL, v&^BIT_BOOT_FSPI_EN)
		c.clr32(REG_GPIO_MUXCFG, BIT_FSPI_EN)
	}
	return c.err
}

// txDescriptor builds the 48-byte header of a bulk OUT transfer.
func txDescriptor(size, offset int, qsel uint32) []byte {
	d := make([]byte, txDescSize, txDescSize+size)
	le.PutUint32(d[0:], uint32(size)|uint32(offset)<<16)
	le.PutUint32(d[4:], qsel<<8)
	var sum uint16
	for i := 0; i < 32; i += 2 {
		sum ^= le.Uint16(d[i:])
	}
	le.PutUint16(d[28:], sum)
	return d
}

// send writes one packet to the high-priority queue, which carries firmware
// pages and firmware commands. Neither goes on the air.
func (c *Chip) send(payload []byte, offset int, qsel uint32) {
	if c.err != nil {
		return
	}
	if _, err := c.dev.Bulk(c.out[0], append(txDescriptor(len(payload), offset, qsel), payload...), ioTimeout); err != nil {
		c.err = fmt.Errorf("bulk out: %w", err)
	}
}

// writeReservedPage puts data at the start of the TX FIFO.
func (c *Chip) writeReservedPage(data []byte) {
	if (len(data)+txDescSize)%512 == 0 {
		data = append(data[:len(data):len(data)], 0) // avoid a zero-length packet
	}
	c.write16(REG_FIFOPAGE_CTRL_2, BIT_BCN_VALID_V1)
	cr := c.read8(REG_CR + 1)
	c.write8(REG_CR+1, cr|BIT_ENSWBCN>>8)
	c.send(data, txDescSize, qselBeacon)
	c.poll("reserved page", REG_FIFOPAGE_CTRL_2, 4, BIT_BCN_VALID_V1, BIT_BCN_VALID_V1)
	c.write16(REG_FIFOPAGE_CTRL_2, rsvdBoundary|BIT_BCN_VALID_V1)
	c.write8(REG_CR+1, cr)
}

// loadSection copies one firmware section into the chip's CPU memory, by way
// of the TX FIFO and the internal DMA engine.
func (c *Chip) loadSection(dst uint32, data []byte) {
	c.set32(REG_DDMA_CH0CTRL, BIT_DDMACH0_RESET_CHKSUM_STS)
	for off := 0; off < len(data) && c.err == nil; off += fwChunk {
		chunk := data[off:min(off+fwChunk, len(data))]
		c.writeReservedPage(chunk)
		ctrl := uint32(BIT_DDMACH0_CHKSUM_EN | BIT_DDMACH0_OWN | len(chunk)&BIT_MASK_DDMACH0_DLEN)
		if off > 0 {
			ctrl |= BIT_DDMACH0_CHKSUM_CONT
		}
		c.poll("firmware DMA", REG_DDMA_CH0CTRL, 4, BIT_DDMACH0_OWN, 0)
		c.write32(REG_DDMA_CH0SA, OCPBASE_TXBUF_88XX+txDescSize)
		c.write32(REG_DDMA_CH0DA, dst+uint32(off))
		c.write32(REG_DDMA_CH0CTRL, ctrl)
		c.poll("firmware DMA", REG_DDMA_CH0CTRL, 4, BIT_DDMACH0_OWN, 0)
	}
	if c.read32(REG_DDMA_CH0CTRL)&BIT_DDMACH0_CHKSUM_STS != 0 {
		c.fail("firmware checksum rejected at %#x", dst)
	}
	ok := uint32(BIT_DMEM_DW_OK | BIT_DMEM_CHKSUM_OK)
	if dst < OCPBASE_DMEM_88XX {
		ok = BIT_IMEM_DW_OK | BIT_IMEM_CHKSUM_OK
	}
	c.set8(REG_MCUFW_CTRL, ok)
}

type fwSection struct {
	addr uint32
	data []byte
}

// parseFirmware splits an image into its DMEM, IMEM and optional EMEM parts.
func parseFirmware(fw []byte) ([]fwSection, error) {
	if len(fw) < fwHeaderSize || le.Uint16(fw) != 0x8822 {
		return nil, ErrFirmware
	}
	u32 := func(off int) uint32 { return le.Uint32(fw[off:]) }
	parts := []struct{ addr, size uint32 }{{u32(0x20), u32(0x24)}, {u32(0x3c), u32(0x30)}}
	if fw[0x18]&(1<<4) != 0 && u32(0x34) != 0 {
		parts = append(parts, struct{ addr, size uint32 }{u32(0x38), u32(0x34)})
	}
	var out []fwSection
	rest := fw[fwHeaderSize:]
	for _, p := range parts {
		n := uint64(p.size) + fwChecksum
		if n > uint64(len(rest)) {
			return nil, ErrFirmware
		}
		out = append(out, fwSection{p.addr &^ (1 << 31), rest[:n]})
		rest = rest[n:]
	}
	if len(rest) != 0 {
		return nil, ErrFirmware
	}
	return out, nil
}

func (c *Chip) loadFirmware(fw []byte) error {
	sections, err := parseFirmware(fw)
	if err != nil {
		return err
	}
	c.fwVersion = fmt.Sprintf("%d.%d.%d", le.Uint16(fw[4:]), fw[6], fw[7])

	lte := c.readLTE(0x38)
	// Stop the chip's CPU.
	c.clr8(REG_SYS_FUNC_EN+1, BIT_FEN_CPUEN)
	c.clr8(REG_RSV_CTRL+1, BIT_WLMCU_IOIF)

	// Route the download through the high-priority queue, and undo it after.
	type saved struct {
		addr uint32
		size int
		v    uint32
	}
	restore := []saved{
		{REG_TXDMA_PQ_MAP + 1, 1, c.read8(REG_TXDMA_PQ_MAP + 1)},
		{REG_CR, 1, c.read8(REG_CR)},
		{REG_H2CQ_CSR, 4, BIT_H2CQ_FULL},
		{REG_FIFOPAGE_INFO_1, 2, c.read16(REG_FIFOPAGE_INFO_1)},
		{REG_RQPN_CTRL_2, 4, c.read32(REG_RQPN_CTRL_2) | BIT_LD_RQPN},
		{REG_BCN_CTRL, 1, c.read8(REG_BCN_CTRL)},
	}
	c.write8(REG_TXDMA_PQ_MAP+1, dmaHigh<<6)
	c.write8(REG_CR, BIT_HCI_TXDMA_EN|BIT_TXDMA_EN)
	c.write32(REG_H2CQ_CSR, BIT_H2CQ_FULL)
	c.write16(REG_FIFOPAGE_INFO_1, 0x200)
	c.write32(REG_RQPN_CTRL_2, restore[4].v)
	c.write8(REG_BCN_CTRL, restore[5].v&^BIT_EN_BCN_FUNCTION|BIT_DIS_TSF_UDT)

	// Reset the CPU platform.
	c.clr8(REG_CPU_DMEM_CON+2, BIT_WL_PLATFORM_RST>>16)
	c.clr8(REG_SYS_CLK_CTRL+1, BIT_CPU_CLK_EN>>8)
	c.set8(REG_CPU_DMEM_CON+2, BIT_WL_PLATFORM_RST>>16)
	c.set8(REG_SYS_CLK_CTRL+1, BIT_CPU_CLK_EN>>8)

	c.write16(REG_MCUFW_CTRL, c.read16(REG_MCUFW_CTRL)&0x3800|BIT_MCUFWDL_EN)
	for _, s := range sections {
		c.loadSection(s.addr, s.data)
	}
	for _, r := range restore {
		c.write(r.addr, r.size, r.v)
	}

	c.write32(REG_TXDMA_STATUS, BTI_PAGE_OVF)
	if v := c.read16(REG_MCUFW_CTRL); v&BIT_CHECK_SUM_OK == BIT_CHECK_SUM_OK {
		c.write16(REG_MCUFW_CTRL, (v|BIT_FW_DW_RDY)&^BIT_MCUFWDL_EN)
	}
	// Start the CPU.
	c.set8(REG_RSV_CTRL+1, BIT_WLMCU_IOIF)
	c.set8(REG_SYS_FUNC_EN+1, BIT_FEN_CPUEN)
	c.writeLTE(0x38, lte)
	c.poll("firmware start", REG_MCUFW_CTRL, 4, FW_READY_MASK, FW_READY)
	return c.err
}

func (c *Chip) readLTE(off uint32) uint32 {
	c.poll("LTE coex", LTECOEX_ACCESS_CTRL, 4, LTECOEX_READY, LTECOEX_READY)
	c.write32(LTECOEX_ACCESS_CTRL, 0x800F0000|off)
	return c.read32(LTECOEX_READ_DATA)
}

func (c *Chip) writeLTE(off, v uint32) {
	c.poll("LTE coex", LTECOEX_ACCESS_CTRL, 4, LTECOEX_READY, LTECOEX_READY)
	c.write32(LTECOEX_WRITE_DATA, v)
	c.write32(LTECOEX_ACCESS_CTRL, 0xC00F0000|off)
}

func (c *Chip) maskLTE(off, mask, v uint32) { c.writeLTE(off, replace(c.readLTE(off), mask, v)) }

func (c *Chip) initMAC() error {
	// Queue to DMA channel mapping and page counts for three bulk OUT pipes.
	c.write16(REG_TXDMA_PQ_MAP, dmaHigh<<14|dmaHigh<<12|dmaLow<<10|dmaLow<<8|dmaNormal<<6|dmaNormal<<4)
	c.write8(REG_CR, 0)
	c.write8(REG_CR, MAC_TRX_ENABLE)
	c.write32(REG_H2CQ_CSR, BIT_H2CQ_FULL)
	c.set8(REG_TXDMA_PQ_MAP, BIT_RXDMA_ARBBW_EN)

	const high, normal, low, extra, gap = 64, 64, 64, 0, 1
	c.write16(REG_FIFOPAGE_INFO_1, high)
	c.write16(REG_FIFOPAGE_INFO_2, low)
	c.write16(REG_FIFOPAGE_INFO_3, normal)
	c.write16(REG_FIFOPAGE_INFO_4, extra)
	c.write16(REG_FIFOPAGE_INFO_5, rsvdBoundary-high-normal-low-extra-gap)
	c.set32(REG_RQPN_CTRL_2, BIT_LD_RQPN)
	c.write16(REG_FIFOPAGE_CTRL_2, rsvdBoundary)
	c.set8(REG_FWHW_TXQ_CTRL+2, BIT_EN_WR_FREE_TAIL>>16)
	c.write16(REG_BCNQ_BDNY_V1, rsvdBoundary)
	c.write16(REG_FIFOPAGE_CTRL_2+2, rsvdBoundary)
	c.write16(REG_BCNQ1_BDNY_V1, rsvdBoundary)
	c.write32(REG_RXFF_BNDY, rxFIFO-c2hBuffer-1)
	const aggDescriptors = 3
	c.mask8(REG_AUTO_LLT_V1, BIT_MASK_BLK_DESC_NUM, aggDescriptors)
	c.write8(REG_AUTO_LLT_V1+3, aggDescriptors)
	c.set8(REG_TXDMA_OFFSET_CHK+1, 1<<1)
	c.set8(REG_AUTO_LLT_V1, BIT_AUTO_INIT_LLT_V1)
	c.poll("TX FIFO init", REG_AUTO_LLT_V1, 4, BIT_AUTO_INIT_LLT_V1, 0)
	c.write8(REG_CR+3, 0)

	// Host to chip command queue.
	const h2cAddr, h2cSize = pageH2CQ << pageShift, pagesH2CQ << pageShift
	c.write32(REG_H2C_HEAD, c.read32(REG_H2C_HEAD)&0xFFFC0000|h2cAddr)
	c.write32(REG_H2C_READ_ADDR, c.read32(REG_H2C_READ_ADDR)&0xFFFC0000|h2cAddr)
	c.write32(REG_H2C_TAIL, c.read32(REG_H2C_TAIL)&0xFFFC0000|(h2cAddr+h2cSize))
	c.write8(REG_H2C_INFO, c.read8(REG_H2C_INFO)&0xFC|0x01)
	c.write8(REG_H2C_INFO, c.read8(REG_H2C_INFO)&0xFB|0x04)
	c.set8(REG_TXDMA_OFFSET_CHK+1, 0x80)
	if wp, rp := c.read32(REG_H2C_PKT_WRITEADDR)&0x3FFFF, c.read32(REG_H2C_PKT_READADDR)&0x3FFFF; wp != rp {
		c.fail("firmware command queue is not empty: write %#x read %#x", wp, rp)
	}

	c.initProtocol()

	// RX descriptors carry PHY status, which holds the signal strength.
	c.write8(REG_RX_DRVINFO_SZ, phyStatusSize)
	c.write8(REG_TRXFF_BNDY+1, c.read8(REG_TRXFF_BNDY+1)&0xF0|0xF)
	c.set32(REG_RCR, BIT_APP_PHYSTS)
	c.clr32(REG_WMAC_OPTION_FUNCTION+4, 1<<8|1<<9)

	// USB high speed DMA bursts.
	c.write8(REG_RXDMA_MODE, replace(BIT_DMA_BURST_CNT|BIT_DMA_MODE, BIT_DMA_BURST_SIZE, BIT_DMA_BURST_SIZE_512))
	c.set16(REG_TXDMA_OFFSET_CHK, BIT_DROP_DATA_EN)

	// Collect received frames, up to 20 KiB or a short time, for each transfer.
	const pages, timeout = 5, 0x20
	c.set8(REG_TXDMA_PQ_MAP, BIT_RXDMA_AGG_EN)
	c.clr8(REG_RXDMA_AGG_PG_TH+3, 1<<7)
	c.write16(REG_RXDMA_AGG_PG_TH, timeout<<8|pages)
	return c.err
}

// initProtocol is rtw8822b_mac_init.
func (c *Chip) initProtocol() {
	c.clr8(REG_SW_AMPDU_BURST_MODE_CTRL, BIT_PRE_TX_CMD)
	c.write8(REG_AMPDU_MAX_TIME_V1, WLAN_AMPDU_MAX_TIME)
	c.set8(REG_TX_HANG_CTRL, BIT_EN_EOF_V1)
	c.write32(REG_PROT_MODE_CTRL, WLAN_RTS_LEN_TH|WLAN_RTS_TX_TIME_TH<<8|
		WLAN_MAX_AGG_PKT_LIMIT<<16|WLAN_RTS_MAX_AGG_PKT_LIMIT<<24)
	c.write16(REG_BAR_MODE_CTRL+2, WLAN_BAR_RETRY_LIMIT|WLAN_RA_TRY_RATE_AGG_LIMIT<<8)
	c.write8(REG_FAST_EDCA_VOVI_SETTING, FAST_EDCA_VO_TH)
	c.write8(REG_FAST_EDCA_VOVI_SETTING+2, FAST_EDCA_VI_TH)
	c.write8(REG_FAST_EDCA_BEBK_SETTING, FAST_EDCA_BE_TH)
	c.write8(REG_FAST_EDCA_BEBK_SETTING+2, FAST_EDCA_BK_TH)
	c.clr8(REG_TIMER0_SRC_SEL, BIT_TSFT_SEL_TIMER0)
	c.write16(REG_TXPAUSE, 0)
	c.write8(REG_SLOT, WLAN_SLOT_TIME)
	c.write8(REG_PIFS, WLAN_PIFS_TIME)
	c.write32(REG_SIFS, WLAN_SIFS_CFG)
	c.write16(REG_EDCA_VO_PARAM+2, WLAN_VO_TXOP_LIMIT)
	c.write16(REG_EDCA_VI_PARAM+2, WLAN_VI_TXOP_LIMIT)
	c.write32(REG_RD_NAV_NXT, WLAN_NAV_CFG)
	c.write16(REG_RXTSF_OFFSET_CCK, WLAN_RX_TSF_CFG)
	c.set8(REG_BCN_CTRL, BIT_EN_BCN_FUNCTION)
	c.write32(REG_TBTT_PROHIBIT, WLAN_TBTT_TIME)
	c.write8(REG_DRVERLYINT, WLAN_DRV_EARLY_INT)
	c.write8(REG_BCNDMATIM, WLAN_BCN_DMA_TIME)
	c.clr8(REG_TX_PTCL_CTRL+1, BIT_SIFS_BK_EN>>8)
	c.write32(REG_RXFLTMAP0, WLAN_RX_FILTER0)
	c.write16(REG_RXFLTMAP2, WLAN_RX_FILTER2)
	c.write32(REG_RCR, WLAN_RCR_CFG)
	c.write8(REG_RX_PKT_LIMIT, WLAN_RXPKT_MAX_SZ_512)
	c.write8(REG_TCR+2, WLAN_TX_FUNC_CFG2)
	c.write8(REG_TCR+1, WLAN_TX_FUNC_CFG1)
	c.write32(REG_WMAC_OPTION_FUNCTION+8, WLAN_MAC_OPT_FUNC2)
	c.write8(REG_WMAC_OPTION_FUNCTION+4, WLAN_MAC_OPT_NORM_FUNC1)
	c.set8(REG_SND_PTCL_CTRL, BIT_DIS_CHK_VHTSIGB_CRC)
}

// command sends one 32-byte H2C packet to the firmware.
func (c *Chip) command(sub uint32, size uint32, word2 uint32) {
	var p [32]byte
	le.PutUint32(p[0:], 0x01|0xFF<<8|sub<<16)
	le.PutUint32(p[4:], 8+size|uint32(c.h2cSeq)<<16)
	le.PutUint32(p[8:], word2)
	c.h2cSeq++
	c.send(p[:], 0, qselH2C)
}

// mailbox sends a short command to the firmware through registers.
func (c *Chip) mailbox(w0, w1 uint32) {
	box := c.h2cBox
	c.h2cBox = (box + 1) % 4
	c.poll("firmware mailbox", REG_HMETFR, 1, 1<<box, 0)
	c.write32(REG_HMEBOX0_EX+4*box, w1)
	c.write32(REG_HMEBOX0+4*box, w0)
}
