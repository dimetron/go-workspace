package usb

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// TestSignalsDoNotAbortTransfers needs the adapter: GO_WORKSPACE_HARDWARE=1.
// Go preempts threads with SIGURG, and a signal that reaches a thread inside
// IOKit makes the transfer fail with kIOReturnAborted.
func TestSignalsDoNotAbortTransfers(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_HARDWARE") == "" {
		t.Skip("set GO_WORKSPACE_HARDWARE=1 to use the real adapter")
	}
	d, err := Open(ID{Vendor: 0x2357, Product: 0x012d})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Microsecond):
				syscall.Kill(os.Getpid(), syscall.SIGURG)
			}
		}
	}()
	// The radio is off, so nothing arrives and each read must time out.
	for range 10 {
		start := time.Now()
		_, err := d.Bulk(0x84, make([]byte, 512), 300*time.Millisecond)
		if !errors.Is(err, ErrTimeout) {
			t.Errorf("read ended after %v: %v", time.Since(start), err)
		}
	}
}
