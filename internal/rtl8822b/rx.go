package rtl8822b

const (
	rxDescSize = 24
	fcsSize    = 4
)

// Frame is one received 802.11 frame.
type Frame struct {
	Data    []byte // MAC header and body, without the FCS
	Signal  int    // dBm, 0 if unknown
	Rate    uint8  // hardware rate index
	Channel int    // channel tuned at the time of reception
}

// ParseFrames splits one USB transfer into frames. It drops firmware messages
// and frames that failed their checksum.
func ParseFrames(b []byte, f func(Frame)) {
	for len(b) >= rxDescSize {
		w0, w2, w3 := le.Uint32(b), le.Uint32(b[8:]), le.Uint32(b[12:])
		size := int(w0 & 0x3fff)
		info := int(w0>>16&0xf) * 8
		start := rxDescSize + info + int(w0>>24&3)
		end := start + size
		if size == 0 || end > len(b) {
			return
		}
		const crcError, icvError, hasPHY, isC2H = 1 << 14, 1 << 15, 1 << 26, 1 << 28
		if w0&(crcError|icvError) == 0 && w2&isC2H == 0 && size > fcsSize {
			fr := Frame{Data: b[start : end-fcsSize], Rate: uint8(w3 & 0x7f)}
			if status := b[start-info : start]; w0&hasPHY != 0 && len(status) >= 4 {
				fr.Signal = signal(status)
			}
			f(fr)
		}
		next := (end + 7) &^ 7
		if next >= len(b) {
			return
		}
		b = b[next:]
	}
}

// signal returns the strongest antenna's power in dBm.
func signal(status []byte) int {
	const offset = 110
	switch status[0] & 0xf {
	case 0: // CCK, received on antenna A only
		return int(status[1]) - offset
	case 1: // OFDM, antennas A and B
		return max(int(status[1]), int(status[2])) - offset
	}
	return 0
}
