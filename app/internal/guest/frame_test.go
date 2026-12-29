//go:build !windows

package guest

import (
	"testing"

	"github.com/creack/pty"
)

func TestHandleFrame(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skip("no pseudo-terminal:", err)
	}
	defer master.Close()
	defer slave.Close()
	for _, bad := range [][]byte{nil, {}, {1}, {1, 0, 80, 0}, {9, 1, 2}} {
		handleFrame(ptyTerminal{File: master}, bad)
	}
	handleFrame(ptyTerminal{File: master}, []byte{1, 1, 44, 0, 50})
	if size, err := pty.GetsizeFull(slave); err != nil || size.Cols != 300 || size.Rows != 50 {
		t.Errorf("%+v %v", size, err)
	}
	handleFrame(ptyTerminal{File: master}, []byte("\x00hi\n"))
	buf := make([]byte, 8)
	if n, _ := slave.Read(buf); string(buf[:n]) != "hi\n" {
		t.Errorf("shell got %q", buf[:n])
	}
}
