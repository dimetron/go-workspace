package workspace

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestDescribe(t *testing.T) {
	sockets := map[string]string{"/tmp/a/guest.sock": "w1"}
	for _, c := range []struct {
		args            []string
		name, kind, who string
	}{
		{[]string{"/x/go-workspace", "run", "--usb=none", "image.tar"}, "go-workspace run", "helper", ""},
		{[]string{"/x/go-workspace", "exec", "-S", "/tmp/a/guest.sock", "-i", "-t", "--", "zsh"}, "terminal", "terminal", "w1"},
		{[]string{"/x/go-workspace", "exec", "-S", "/tmp/a/guest.sock", "--", "git", "status"}, "git", "command", "w1"},
		{nil, "process", "helper", ""},
	} {
		name, kind, who := describe(c.args, sockets)
		if name != c.name || kind != c.kind || who != c.who {
			t.Errorf("%v: %q %q %q", c.args, name, kind, who)
		}
	}
}

// TestProcessList starts a child that has a child, and reads both.
func TestProcessList(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "sleep 30 & wait")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	var pids []int32
	for i := 0; i < 50 && len(pids) < 2; i++ {
		time.Sleep(50 * time.Millisecond)
		pids, _ = descendants(os.Getpid())
	}
	if len(pids) != 2 {
		t.Fatalf("descendants: %v", pids)
	}
	if args := arguments(pids[0]); len(args) != 3 || args[0] != "/bin/sh" && args[0] != "sh" {
		t.Errorf("arguments: %q", args)
	}
	if args := arguments(pids[1]); len(args) != 2 || args[1] != "30" {
		t.Errorf("arguments: %q", args)
	}
}
