//go:build !windows

package guest

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go-workspace/app/internal/keychain"
)

// TestLiveRunLog boots a guest, kills its helper as a crash would, and reads
// what the run log says about it.
func TestLiveRunLog(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp("", "log") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("GVX_DEBUG_LOG", "")
	stopped := make(chan Status, 10)
	g := New(Config{
		ID: "logtest", Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"),
		Cache: filepath.Join(root, "linux/cache"), Folder: home, Passwords: &keychain.Memory{},
		Changed: func(s Status) {
			if s.State == "stopped" && s.Error != "" {
				stopped <- s
			}
		},
	}, Net{})

	if err := g.Start(Settings{Network: "none"}); err != nil {
		t.Fatal(err)
	}
	p := g.Current()
	if err := syscall.Kill(p.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-stopped:
		if s.Error != "The guest stopped: signal: killed." {
			t.Errorf("the window says %q", s.Error)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the end of the guest was not reported")
	}
	b, err := os.ReadFile(filepath.Join(home, "Library/Logs/go-workspace/guests/logtest/latest.log"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	t.Logf("run log:\n%s", s)
	for _, want := range []string{"starting: ", "GVX_DEBUG_LOG=1", "helper pid", "ready after", "Starting watchdog", "signal: killed; nobody asked it to"} {
		if !strings.Contains(s, want) {
			t.Errorf("the run log has no %q", want)
		}
	}
}
