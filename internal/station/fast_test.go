package station

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
	"time"

	"go-workspace/internal/dot11"
)

// recorder is a radio that keeps what is sent.
type recorder struct {
	frames [][]byte
	kinds  []Kind
}

func (r *recorder) Associated(uint16) error { return nil }
func (r *recorder) Transmit(f []byte, k Kind) error {
	r.frames, r.kinds = append(r.frames, bytes.Clone(f)), append(r.kinds, k)
	return nil
}
func (r *recorder) last() ([]byte, Kind) { return r.frames[len(r.frames)-1], r.kinds[len(r.kinds)-1] }

// fastStation returns a station that is linked to an open 802.11ac network.
func fastStation() (*Station, *recorder, *[]string) {
	ht, operation, vht := make([]byte, 26), make([]byte, 22), make([]byte, 12)
	ht[0], ht[3], ht[4], operation[1] = 2, 0xff, 0xff, 1|1<<2
	le.PutUint16(vht[4:], 0xfffa)
	n := dot11.Network{BSSID: bssid, SSID: []byte("test"), Channel: 44, HT: ht, HTOperation: operation, VHT: vht, VHTOperation: []byte{1, 42, 0}}
	var got []string
	r := &recorder{}
	st, err := New(r, n, client, "", func(f []byte) { got = append(got, string(f[14:])) })
	if err != nil {
		panic(err)
	}
	st.joined, st.up = true, true
	return st, r, &got
}

func dataFrame(sequence, priority int, body string) []byte {
	h := make([]byte, 26)
	h[0], h[1] = 0x88, 0x02
	copy(h[4:], client[:])
	copy(h[10:], bssid[:])
	copy(h[16:], remote[:])
	le.PutUint16(h[22:], uint16(sequence%sequences)<<4)
	h[24] = byte(priority)
	return append(h, "\xaa\xaa\x03\x00\x00\x00\x08\x00"+body...)
}

func action(body ...byte) []byte {
	h := make([]byte, 24)
	h[0] = 0xd0
	copy(h[4:], client[:])
	copy(h[10:], bssid[:])
	return append(h, body...)
}

func TestReceiveAggregates(t *testing.T) {
	st, r, got := fastStation()
	// An agreement for priority 5 with 64 frames, from sequence number 4094.
	st.Handle(action(3, 0, 9, 1<<1|5<<2, 16, 0, 0, 0xe0, 0xff))
	if f, kind := r.last(); kind != Management || !bytes.Equal(f[24:], []byte{3, 1, 9, 0, 0, 1<<1 | 5<<2, 16, 0, 0}) {
		t.Fatalf("answered % x", f)
	}
	expect := func(want ...string) {
		t.Helper()
		if !slices.Equal(*got, want) {
			t.Fatalf("delivered %q, want %q", *got, want)
		}
		*got = nil
	}
	st.Handle(dataFrame(4095, 5, "b"))
	st.Handle(dataFrame(4097, 5, "d"))
	st.Handle(dataFrame(4095, 5, "again"))
	expect()
	st.Handle(dataFrame(0, 0, "other priority"))
	expect("other priority")
	st.Handle(dataFrame(4094, 5, "a"))
	expect("a", "b")
	st.Handle(dataFrame(4094, 5, "late repeat"))
	st.Handle(dataFrame(4096, 5, "c"))
	expect("c", "d")

	// A frame that never comes holds the others only for a short time.
	st.Handle(dataFrame(4099, 5, "f"))
	expect()
	time.Sleep(holdFrames + 10*time.Millisecond)
	beacon := action()
	beacon[0] = 0x80
	st.Handle(beacon)
	expect("f")
	// The end of the agreement delivers what is held.
	st.Handle(dataFrame(4102, 5, "i"))
	st.Handle(action(3, 2, 0, 1<<3|5<<4, 0, 0))
	expect("i")
	if st.windows[5] != nil {
		t.Error("the agreement did not end")
	}
}

func TestSendAggregates(t *testing.T) {
	st, r, _ := fastStation()
	packet := slices.Concat(remote[:], client[:], []byte("\x08\x00hello"))
	st.Send(packet)
	if f, kind := r.last(); kind != Data || f[0] != 0x88 || len(f) != 26+8+5 || le.Uint16(f[22:])>>4 != 1 {
		t.Errorf("%v % x", kind, f)
	}
	st.askBlockAck()
	f, _ := r.last()
	if want := []byte{3, 0, 1, 1 << 1, 16, 0, 0, 2 << 4, 0}; !bytes.Equal(f[24:], want) {
		t.Errorf("asked % x, want % x", f[24:], want)
	}
	st.Handle(action(3, 1, 7, 0, 0, 2, 16, 0, 0)) // another token
	st.Send(packet)
	if _, kind := r.last(); kind != Data {
		t.Error("sends aggregates without consent")
	}
	st.Handle(action(3, 1, 1, 0, 0, 2, 16, 0, 0))
	st.Send(packet)
	if _, kind := r.last(); kind != Aggregated {
		t.Error("does not send aggregates")
	}
	st.Handle(action(3, 2, 0, 0, 0, 0)) // the access point ends it
	st.Send(packet)
	if _, kind := r.last(); kind != Data {
		t.Error("goes on with aggregates")
	}
	sent := len(r.frames)
	for range 10 {
		st.askBlockAck()
	}
	if n := len(r.frames) - sent; n != blockAsks {
		t.Errorf("asked %d times", n)
	}
}

func TestPacketsInOneFrame(t *testing.T) {
	st, _, got := fastStation()
	part := func(to [6]byte, text string) []byte {
		b := slices.Concat(to[:], remote[:], []byte{0, byte(8 + len(text))}, []byte("\xaa\xaa\x03\x00\x00\x00\x08\x00"+text))
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		return b
	}
	f := dataFrame(1, 0, "")[:26]
	f[24] |= 0x80
	st.Handle(slices.Concat(f, part(client, "one"), part(client, "second"), part(remote, "not for us"), part([6]byte{255, 255, 255, 255, 255, 255}, "all")))
	if !slices.Equal(*got, []string{"one", "second", "all"}) {
		t.Errorf("%q", *got)
	}
	// An ordinary frame that was turned into an aggregate.
	*got = nil
	f = dataFrame(2, 0, string(part(client, "injected")))
	f[24] |= 0x80
	st.Handle(f)
	if len(*got) != 0 {
		t.Errorf("accepted %q", *got)
	}
}

// FuzzWindow sends numbered frames in any order and with gaps, and checks that
// what comes out is in order and without repeats.
func FuzzWindow(f *testing.F) {
	f.Add(uint16(4090), []byte{0, 2, 1, 1, 70, 3, 0})
	f.Fuzz(func(t *testing.T, first uint16, steps []byte) {
		first %= sequences
		w := &window{next: first, size: windowSize}
		now, last := time.Time{}, -1
		deliver := func(b []byte) {
			var n int
			fmt.Sscan(string(b[34:]), &n)
			if n <= last {
				t.Fatalf("frame %d after %d", n, last)
			}
			last = n
		}
		base := 0
		for _, s := range steps {
			if s == 255 {
				now = now.Add(holdFrames)
				w.expire(now, deliver)
				continue
			}
			n := base + int(s%100)
			base += int(s % 3)
			w.accept(dataFrame(int(first)+n, 0, fmt.Sprint(n)), now, deliver)
			held := 0
			for _, h := range w.held {
				if h != nil {
					held++
				}
			}
			if held != w.count {
				t.Fatalf("%d frames held, counted %d", held, w.count)
			}
		}
	})
}
