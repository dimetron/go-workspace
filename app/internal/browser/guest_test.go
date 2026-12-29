package browser

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGateway(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "p")
	guest, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip(err)
	}
	defer guest.Close()
	go func() {
		c, err := guest.Accept()
		if err != nil {
			return
		}
		io.ReadFull(c, make([]byte, 3))
		c.Write([]byte{5, 0})
		io.Copy(c, c)
		c.Close()
	}()
	g, err := newGateway(func() (net.Conn, error) { return net.Dial("unix", socket) })
	if err != nil {
		t.Fatal(err)
	}
	defer g.listener.Close()
	talk := func(password string) (string, net.Conn) {
		a, err := net.Dial("tcp", g.listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		a.SetDeadline(time.Now().Add(3 * time.Second))
		a.Write([]byte{5, 1, 2})
		io.ReadFull(a, make([]byte, 2))
		a.Write([]byte("\x01\x0cgo-workspace" + string(rune(len(password))) + password))
		reply := make([]byte, 2)
		io.ReadFull(a, reply)
		if reply[1] != 0 {
			return "refused", a
		}
		a.Write([]byte("hello"))
		echo := make([]byte, 5)
		io.ReadFull(a, echo)
		return string(echo), a
	}
	if got, _ := talk("wrong"); got != "refused" {
		t.Errorf("wrong password: %q", got)
	}
	got, c := talk(g.password)
	if got != "hello" {
		t.Errorf("right password: %q", got)
	}
	g.reset()
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("after reset: %v", err)
	}
}

func TestWebAddress(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":         "https://example.com",
		" example.com/a?b=c ": "https://example.com/a?b=c",
		"192.168.1.1":         "http://192.168.1.1",
		"192.168.1.1:8080/x":  "http://192.168.1.1:8080/x",
		"localhost:3000":      "http://localhost:3000",
		"http://example.com":  "http://example.com",
		"file:///etc/passwd":  "",
		"javascript:alert(1)": "",
		"two words":           "",
		"":                    "",
	} {
		if got, err := webAddress(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q %v, want %q", in, got, err, want)
		}
	}
}
