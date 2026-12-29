package guest

import (
	"bytes"
	"testing"
	"testing/iotest"
)

type keeper struct {
	Conn
	frames [][]byte
}

func (k *keeper) Send(b []byte) error { k.frames = append(k.frames, b); return nil }

// TestSendAll checks that kept frames stay intact and hold no large buffers.
func TestSendAll(t *testing.T) {
	var k keeper
	SendAll(&k, iotest.OneByteReader(bytes.NewReader([]byte("hello"))))
	if got := string(bytes.Join(k.frames, nil)); got != "hello" {
		t.Errorf("%q", got)
	}
	for _, f := range k.frames {
		if cap(f) > 64 {
			t.Errorf("a frame of %d bytes holds %d", len(f), cap(f))
		}
	}
}
