package workspace

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

// TestLivePause checks that programs stand still in a paused workspace and go on
// afterwards, and that it can be copied and stopped meanwhile.
func TestLivePause(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, _ := filepath.Abs("../../..")
	dir := t.TempDir()
	w := New(Config{
		Tool:  cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")),
		Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	sh := func(script string) string {
		t.Helper()
		out, err := w.output(t.Context(), id, "sh", "-c", script)
		if err != nil {
			t.Fatalf("%s: %s %v", script, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	do := func(what string, f func(string) error, state string) {
		t.Helper()
		begun := time.Now()
		if err := f(id); err != nil {
			t.Fatal(what, ": ", err)
		}
		if s, err := w.Status(id); err != nil || s.State != state {
			t.Fatalf("after %s: %+v %v", what, s, err)
		}
		t.Logf("%s took %s", what, time.Since(begun).Round(time.Millisecond))
	}
	if err := w.Pause(id); err == nil {
		t.Error("paused a stopped workspace")
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	// Each line is one tick of 0.1 seconds.
	sh(`(while :; do echo x; sleep 0.1; done) >/root/ticks 2>/dev/null </dev/null & echo $! >/root/pid`)
	time.Sleep(time.Second)
	do("pause", w.Pause, "paused")
	do("pause again", w.Pause, "paused")
	if _, err := w.output(t.Context(), id, "true"); err == nil {
		t.Error("a program started in a paused workspace")
	}
	time.Sleep(5 * time.Second)
	s, err := w.TakeSnapshot(id, "while paused")
	if err != nil || !s.Live {
		t.Errorf("snapshot: %+v %v", s, err)
	}
	if s, _ := w.Status(id); s.State != "paused" {
		t.Error("after the snapshot: ", s.State)
	}
	if _, err := w.output(t.Context(), id, "true"); err == nil {
		t.Error("the snapshot left it running")
	}
	time.Sleep(5 * time.Second)
	do("resume", w.Resume, "running")
	// Over 10 seconds of pause would be 100 lines more.
	if n := sh("wc -l </root/ticks"); len(n) > 2 {
		t.Error("it went on while paused: ", n)
	} else {
		t.Log("ticks: ", n)
	}
	sh("kill -0 $(cat /root/pid)")
	sh("n=$(wc -l </root/ticks); sleep 1; [ $(wc -l </root/ticks) -gt $n ]")
	sh("curl -fsS -m 20 -o /dev/null https://example.com")
	do("pause", w.Pause, "paused")
	do("stop", w.Stop, "stopped")
	if err := w.Resume(id); err == nil {
		t.Error("resumed a stopped workspace")
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	sh("test -s /root/ticks")
}
