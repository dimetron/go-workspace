package sshagent

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestAgent signs and verifies with OpenSSH's own programs through the relay.
func TestAgent(t *testing.T) {
	for _, name := range []string{"ssh-agent", "ssh-add", "ssh-keygen"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(err)
		}
	}
	dir, err := os.MkdirTemp("", "ag") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	real, lent, key := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "key")
	run := func(socket, in, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+socket)
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	agent := exec.Command("ssh-agent", "-D", "-a", real)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { agent.Process.Kill(); agent.Wait() }()
	for range 50 {
		if _, err := os.Stat(real); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if out, err := run(real, "", "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "a test", "-f", key); err != nil {
		t.Fatal(out, err)
	}
	if out, err := run(real, "", "ssh-add", "-q", key); err != nil {
		t.Skip(out, err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}

	l, err := net.Listen("unix", lent)
	if err != nil {
		t.Fatal(err)
	}
	toMac, fromGuest := io.Pipe()
	toGuest, fromMac := io.Pipe()
	dial := func() (net.Conn, error) { return net.Dial("unix", real) }
	go Listen(l, toGuest, fromGuest)
	ended := make(chan error, 1)
	go func() { ended <- Relay(toMac, fromMac, dial) }()

	if out, err := run(lent, "", "ssh-add", "-l"); err != nil || !strings.Contains(out, "a test") {
		t.Fatal(out, err)
	}
	signature, err := run(lent, "text", "ssh-keygen", "-q", "-Y", "sign", "-n", "git", "-f", key+".pub")
	if err != nil || !strings.Contains(signature, "BEGIN SSH SIGNATURE") {
		t.Fatal(signature, err)
	}
	if out, err := run(lent, "", "ssh-add", "-D"); err == nil {
		t.Error("the guest could delete keys: ", out)
	}
	c, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if keys, err := Keys(c); err != nil || !slices.Equal(keys, []string{"a test"}) {
		t.Error(keys, err)
	}
	fromGuest.Close()
	if err := <-ended; !errors.Is(err, io.EOF) {
		t.Error(err)
	}
}

// TestHostileGuest sends what no honest guest would.
func TestHostileGuest(t *testing.T) {
	dial := func() (net.Conn, error) { return nil, errors.New("no agent") }
	var in, out bytes.Buffer
	f := &frames{w: &in}
	for id := range uint32(100) {
		f.send(id, []byte{signRequest})
	}
	for range 100 {
		f.send(1, []byte{17}) // add a key
	}
	in.Write([]byte{0, 0, 0, 9, 0xff, 0xff, 0xff, 0xff})
	if err := Relay(&in, &out, dial); !errors.Is(err, errTooLong) {
		t.Error(err)
	}
}

func FuzzKeys(f *testing.F) {
	f.Add([]byte{listAnswer, 0, 0, 0, 1, 0, 0, 0, 1, 'k', 0, 0, 0, 1, 'c'})
	f.Fuzz(func(t *testing.T, answer []byte) {
		a, b := net.Pipe()
		go func() {
			readMessage(b)
			writeMessage(b, answer)
			b.Close()
		}()
		Keys(a)
		a.Close()
	})
}
