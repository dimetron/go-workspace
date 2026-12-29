package rtl8822b

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"go-workspace/internal/usb"
)

var le = binary.LittleEndian

const (
	chipID    = 0x0a // RTL8822B
	regChipID = 0xfc
)

// Chip is one powered radio. Its methods are not safe for concurrent use,
// except that Receive and Transmit may run next to each other and to the rest.
type Chip struct {
	dev usb.Device
	in  uint8
	out []uint8
	err error

	cut       uint32
	rfe, xtal uint32
	mac       [6]byte
	fwVersion string
	power     [2]pathPower
	h2cSeq    uint16
	h2cBox    uint32
	channel   atomic.Int32
	tuned     tuning
	link      link
}

// Info describes the adapter.
type Info struct {
	Chip     string           `json:"chip"`
	Cut      string           `json:"cut"`
	MAC      net.HardwareAddr `json:"-"`
	Address  string           `json:"mac"`
	Firmware string           `json:"firmware"`
	FrontEnd int              `json:"rf_front_end"`
	Antennas int              `json:"antennas"`
}

// Start powers the radio, loads its firmware and gets it ready to receive.
// The caller must Close the chip, and closes dev itself afterwards.
func Start(dev usb.Device, firmware []byte) (*Chip, error) {
	c := &Chip{dev: dev}
	for _, ep := range usb.Endpoints(dev.Descriptors()) {
		if ep.Attributes&3 != 2 {
			continue
		}
		if ep.Address&0x80 != 0 {
			c.in = ep.Address
		} else {
			c.out = append(c.out, ep.Address)
		}
	}
	if c.in == 0 || len(c.out) != 3 {
		return nil, fmt.Errorf("rtl8822b: unexpected endpoints: in %#x, out %#x", c.in, c.out)
	}
	if id := c.read8(regChipID); c.err != nil || id != chipID {
		return nil, fmt.Errorf("rtl8822b: chip id %#x is not an RTL8822B: %w", id, errors.Join(c.err, errors.ErrUnsupported))
	}
	cfg := c.read32(REG_SYS_CFG1)
	c.cut = cfg >> 12 & 0xf
	if cfg&BIT_RF_TYPE_ID == 0 {
		return nil, fmt.Errorf("rtl8822b: single antenna version: %w", errors.ErrUnsupported)
	}

	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"power on", c.powerOn},
		{"load firmware", func() error { return c.loadFirmware(firmware) }},
		{"read efuse", c.readEfuse},
		{"start MAC", c.initMAC},
		{"start PHY", c.initPHY},
		{"start firmware", c.startFirmware},
		{"set antenna", c.takeAntenna},
		{"start receiver", c.startReceiver},
	} {
		if err := step.run(); err != nil {
			c.Close()
			return nil, fmt.Errorf("rtl8822b: %s: %w", step.name, err)
		}
	}
	return c, nil
}

func (c *Chip) startFirmware() error {
	const generalInfo, phyInfo, rf2T2R, antennas = 0x0D, 0x11, 2, 3
	c.command(generalInfo, 4, (pageFirmware-rsvdBoundary)<<16)
	c.command(phyInfo, 8, c.rfe|rf2T2R<<8|c.cut<<16|antennas<<24|antennas<<28)
	return c.err
}

func (c *Chip) startReceiver() error {
	// Nothing may go on the air before Enable. Pausing every TX queue
	// enforces that.
	c.write16(REG_TXPAUSE, 0xffff)
	c.write32(REG_RCR, BIT_APP_FCS|BIT_APP_MIC|BIT_APP_ICV|BIT_PKTCTL_DLEN|
		BIT_HTC_LOC_CTRL|BIT_APP_PHYSTS|BIT_AB|BIT_AM|BIT_APM|BIT_VHT_DACK)
	return c.err
}

// Close powers the radio off. It works after errors too, so that the next
// Start finds the chip in a known state.
func (c *Chip) Close() error {
	c.link.stop()
	c.err = nil
	c.powerOff()
	return c.err
}

// Info returns what Start learned about the adapter.
func (c *Chip) Info() Info {
	mac := net.HardwareAddr(c.mac[:])
	return Info{Chip: "RTL8822BU", Cut: string(rune('A' + c.cut)), MAC: mac, Address: mac.String(),
		Firmware: c.fwVersion, FrontEnd: int(c.rfe), Antennas: 2}
}

// Receive passes received frames to f until ctx ends. f runs on one goroutine
// at a time and must not keep the frame.
func (c *Chip) Receive(ctx context.Context, f func(Frame)) error {
	// The chip can hold only 24 KiB, less than one aggregate. So there must
	// always be a read waiting for it, whatever f does meanwhile.
	const (
		buffers = 64
		bufSize = 32768
	)
	// But the reads time out one after the other, which would slow down scans.
	readers := 3
	c.link.mu.Lock()
	if c.link.on {
		readers = 8
	}
	c.link.mu.Unlock()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	type transfer struct {
		buf     []byte
		size    int
		channel int
	}
	free, full := make(chan []byte, buffers), make(chan transfer, buffers)
	for range buffers {
		free <- nil // allocated when it is needed
	}
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() {
			for ctx.Err() == nil {
				buf := <-free
				if buf == nil {
					buf = make([]byte, bufSize)
				}
				n, err := c.dev.Bulk(c.in, buf, 100*time.Millisecond)
				switch {
				case errors.Is(err, usb.ErrTimeout):
					err = nil
				case errors.Is(err, usb.ErrStall):
					err = c.dev.ClearHalt(c.in)
				}
				if err != nil {
					cancel(fmt.Errorf("receive: %w", err))
					return
				}
				full <- transfer{buf, n, int(c.channel.Load())}
			}
		})
	}
	go func() {
		wg.Wait()
		close(full)
	}()
	for t := range full {
		ParseFrames(t.buf[:t.size], func(fr Frame) {
			fr.Channel = t.channel
			f(fr)
		})
		free <- t.buf
	}
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}
