package usbproxy

import (
	"errors"
	"testing"
	"time"

	"z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/errors/linuxerr"

	"go-workspace/internal/usb"
)

// signalled is a task context with a pending signal: Block fails at once.
type signalled struct {
	context.Context
	killed bool
}

func (signalled) Block(<-chan struct{}) error { return linuxerr.ErrInterrupted }
func (s signalled) Killed() bool              { return s.killed }

func TestWaitLetsBoundedTransfersFinish(t *testing.T) {
	aborted := make(chan struct{})
	n, err := wait(signalled{Context: context.Background()}, time.Second, func() { close(aborted) }, func() (int, error) {
		select {
		case <-aborted:
			return 0, usb.ErrAborted
		case <-time.After(20 * time.Millisecond):
			return 4144, nil
		}
	})
	if n != 4144 || err != nil {
		t.Errorf("a signal cut a write short: n=%d err=%v", n, err)
	}
}

func TestWaitStopsWhenItMust(t *testing.T) {
	for _, tc := range []struct {
		name    string
		killed  bool
		timeout time.Duration
	}{
		{"killed task", true, time.Second},
		{"transfer without a timeout", false, 0},
	} {
		aborted := make(chan struct{})
		_, err := wait(signalled{context.Background(), tc.killed}, tc.timeout, func() { close(aborted) }, func() (int, error) {
			<-aborted
			return 0, usb.ErrAborted
		})
		if !errors.Is(err, linuxerr.EINTR) {
			t.Errorf("%s: %v, want EINTR", tc.name, err)
		}
	}
}

func TestTopology(t *testing.T) {
	desc := []byte{
		18, 1, 0x10, 2, 0, 0, 0, 64, 0x57, 0x23, 0x2d, 0x01, 0x10, 2, 1, 2, 3, 1,
		9, 2, 0x35, 0, 1, 1, 0, 0x80, 0xfa,
		9, 4, 0, 0, 5, 0xff, 0xff, 0xff, 2,
	}
	top, err := topology(desc, deviceStrings{"Realtek", "802.11ac NIC", "123456"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range top.Devices[0].Children[0].Children {
		got[n.Name] = n.Content
	}
	for name, want := range map[string]string{
		"idVendor": "2357\n", "idProduct": "012d\n", "bcdDevice": "0210\n", "speed": "480\n",
		"serial": "123456\n", "bMaxPower": "500mA\n", "dev": "189:1\n", "version": " 2.10\n",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
	if _, err := topology(desc[:20], deviceStrings{}); err == nil {
		t.Error("accepted truncated descriptors")
	}
}
