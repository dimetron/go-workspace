package station

import (
	"bytes"
	"time"

	"go-workspace/internal/dot11"
)

// This file has what 802.11n and 802.11ac add to a station: the elements that
// announce them, agreements to acknowledge many frames at once, and putting
// frames back in order after some of them were repeated.

const (
	windowSize  = 64 // frames, the most that 802.11n and ac allow
	sequences   = 4096
	holdFrames  = 60 * time.Millisecond // how long to wait for a missing frame
	bestEffort  = 0                     // the only priority that this station sends with
	blockAsks   = 3
	actionFrame = 0xd0
)

// fastElements returns the elements of an association request that ask for f.
func fastElements(f dot11.Fast) []byte {
	const (
		ldpc, wide, noPowerSave, short20, short40 = 1 << 0, 1 << 1, 3 << 2, 1 << 5, 1 << 6
		receiveSTBC                               = 1 << 8
		longest, density                          = 3, 4 << 2 // 64 KiB, 2 µs
	)
	ht := make([]byte, 2+26)
	ht[0], ht[1] = 45, 26
	capabilities := uint16(ldpc | noPowerSave | short20 | receiveSTBC)
	if f.Width > 20 {
		capabilities |= wide | short40
	}
	le.PutUint16(ht[2:], capabilities)
	ht[4] = longest | density
	ht[5], ht[6] = 0xff, 0xff  // MCS 0 to 15
	le.PutUint16(ht[15:], 300) // Mbit/s
	ht[17] = 1                 // sends the same rates
	b := ht
	if f.VHT {
		const (
			vhtLDPC, short80, vhtSTBC = 1 << 4, 1 << 5, 1 << 8
			longestVHT                = 7 << 23
			twoStreamsMCS9            = 0xfffa
		)
		v := make([]byte, 2+12)
		v[0], v[1] = 191, 12
		le.PutUint32(v[2:], vhtLDPC|short80|vhtSTBC|longestVHT)
		le.PutUint16(v[6:], twoStreamsMCS9)
		le.PutUint16(v[8:], 780) // Mbit/s
		le.PutUint16(v[10:], twoStreamsMCS9)
		le.PutUint16(v[12:], 780)
		b = append(b, v...)
	}
	return append(b, 221, 7, 0, 0x50, 0xf2, 2, 0, 1, 0) // WMM, which priorities need
}

// window puts the frames of one priority back in order. A sender repeats lost
// frames of an aggregate after it has sent later ones.
type window struct {
	next  uint16 // the sequence number to deliver next
	size  uint16
	held  [windowSize][]byte // by sequence number
	count int
	since time.Time // when the oldest gap appeared
}

// accept takes one frame and passes those that are in order to deliver.
func (w *window) accept(f []byte, now time.Time, deliver func([]byte)) {
	sequence := le.Uint16(f[22:]) >> 4
	ahead := (sequence - w.next) % sequences
	switch {
	case ahead >= sequences/2:
		return // a repeat of a frame that was delivered
	case ahead >= w.size: // the sender gave up on older frames
		w.advance((sequence-w.size+1)%sequences, deliver)
		w.release(now, deliver)
		ahead = (sequence - w.next) % sequences
	}
	if ahead == 0 {
		w.next = (w.next + 1) % sequences
		deliver(f)
		w.release(now, deliver)
		return
	}
	if slot := &w.held[sequence%windowSize]; *slot == nil {
		if w.count == 0 {
			w.since = now
		}
		*slot = bytes.Clone(f)
		w.count++
	}
}

// release delivers held frames up to the next gap.
func (w *window) release(now time.Time, deliver func([]byte)) {
	for w.count > 0 {
		f := w.take()
		if f == nil {
			w.since = now // another gap
			return
		}
		deliver(f)
	}
}

// take returns the next frame, or nil if it is missing, and moves on if not.
func (w *window) take() []byte {
	slot := &w.held[w.next%windowSize]
	f := *slot
	if f != nil {
		*slot = nil
		w.count--
		w.next = (w.next + 1) % sequences
	}
	return f
}

// advance moves the window to begin at sequence number to.
func (w *window) advance(to uint16, deliver func([]byte)) {
	for w.next != to && w.count > 0 {
		if f := w.take(); f != nil {
			deliver(f)
		} else {
			w.next = (w.next + 1) % sequences
		}
	}
	w.next = to
}

// expire gives up on frames that are missing for too long.
func (w *window) expire(now time.Time, deliver func([]byte)) {
	if w.count == 0 || now.Sub(w.since) < holdFrames {
		return
	}
	for w.held[w.next%windowSize] == nil {
		w.next = (w.next + 1) % sequences
	}
	w.release(now, deliver)
}

// handleBlockAck processes the agreements about acknowledging many frames at
// once. The radio sends the acknowledgements themselves.
func (s *Station) handleBlockAck(body []byte) {
	const category, request, response, end = 3, 0, 1, 2
	if len(body) < 6 || body[0] != category {
		return
	}
	switch {
	case body[1] == request && len(body) >= 9:
		const immediate = 1 << 1
		parameters := le.Uint16(body[3:])
		priority := parameters >> 2 & 0xf
		if parameters&immediate == 0 {
			return
		}
		size := parameters >> 6
		if size == 0 || size > windowSize {
			size = windowSize
		}
		if old := s.windows[priority]; old != nil {
			old.advance((old.next+windowSize)%sequences, s.handleData)
		}
		s.windows[priority] = &window{next: le.Uint16(body[7:]) >> 4, size: size}
		answer := []byte{category, response, body[2], 0, 0}
		answer = le.AppendUint16(answer, immediate|priority<<2|size<<6)
		answer = le.AppendUint16(answer, 0) // no timeout
		s.action(answer)
	case body[1] == response && len(body) >= 9:
		s.mu.Lock()
		s.aggregate = body[2] == s.blockToken && le.Uint16(body[3:]) == 0
		s.mu.Unlock()
	case body[1] == end:
		const fromSender = 1 << 11
		parameters := le.Uint16(body[2:])
		if priority := parameters >> 12; parameters&fromSender != 0 {
			if w := s.windows[priority]; w != nil {
				w.advance((w.next+windowSize)%sequences, s.handleData)
				s.windows[priority] = nil
			}
		} else if priority == bestEffort {
			s.mu.Lock()
			s.aggregate, s.blockAsked = false, 0 // ask again
			s.mu.Unlock()
		}
	}
}

func (s *Station) action(body []byte) error {
	return s.radio.Transmit(append(s.header(actionFrame, 0, s.network.BSSID, s.network.BSSID), body...), Management)
}

// askBlockAck asks the access point to acknowledge many frames at once, so
// that the radio can send them together. It does nothing if that is agreed, or
// if the access point does not answer.
func (s *Station) askBlockAck() {
	s.mu.Lock()
	if !s.fast || !s.up || s.aggregate || s.blockAsked >= blockAsks {
		s.mu.Unlock()
		return
	}
	s.blockAsked++
	s.blockToken++
	token, next := s.blockToken, s.sequence+1
	s.mu.Unlock()
	const immediate = 1 << 1
	body := []byte{3, 0, token}
	body = le.AppendUint16(body, immediate|bestEffort<<2|windowSize<<6)
	body = le.AppendUint16(body, 0) // no timeout
	s.action(le.AppendUint16(body, next<<4))
}

// split calls f with the addresses and the contents of each part of an
// aggregate of packets.
func split(body []byte, f func(addresses, contents []byte)) {
	const header = 14
	// An attacker can turn an ordinary frame into an aggregate, because the bit
	// that says so is not protected. It then begins with a SNAP header.
	if bytes.HasPrefix(body, snap) {
		return
	}
	for len(body) >= header {
		end := header + int(be.Uint16(body[12:]))
		if end > len(body) {
			return
		}
		f(body[:12], body[header:end])
		body = body[min((end+3)&^3, len(body)):]
	}
}
