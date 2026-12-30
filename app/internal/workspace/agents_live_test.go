package workspace

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
)

// TestLiveAgentImages checks that the images that Substrate's atelet has unpacked
// survive a stop of the workspace, and that atelet can still tell a crash. It plays
// atelet's part with the files that atelet has, and needs the built tool, an image
// with the present guest/addon, and the internet.
func TestLiveAgentImages(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install k3s in a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := New(Config{
		Tool:  cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")),
		Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"),
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	ctx := t.Context()
	shell := func(script string) string {
		t.Helper()
		out, err := w.output(ctx, id, "bash", "-euc", script)
		if err != nil {
			t.Fatalf("%s: %s %v", script, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	start := func() {
		t.Helper()
		if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
			t.Fatal(err)
		}
		if err := w.AddOn(ctx, id, "k3s", "start"); err != nil {
			t.Fatal(err)
		}
	}
	// atelet keeps its cache if this file has the boot ID, and deletes it otherwise.
	keeps := func() bool {
		return shell("cat /var/lib/ate/cache-boot-id") == shell("cat /proc/sys/kernel/random/boot_id")
	}
	const (
		atelet = "cat /proc/sys/kernel/random/boot_id >/var/lib/ate/cache-boot-id"
		layer  = "/var/lib/ate/image-cache/layers/sha256/1/fs/hello"
		bundle = "/var/lib/ate/actors/1/bundles/1"
	)

	start()
	shell(atelet + "; mkdir -p " + bundle)
	shell("mkdir -p $(dirname " + layer + "); echo hello >" + layer)
	// A pod that does not listen to a polite request must not cost the cache.
	shell(`kubectl run deaf --image=busybox:1.37 --command -- sh -c 'trap "" TERM; while :; do sleep 1; done'`)
	for tries := 0; shell("kubectl get pod deaf -o jsonpath='{.status.phase}'") != "Running"; tries++ {
		if tries == 180 {
			t.Fatal(shell("kubectl describe pod deaf | tail -20"))
		}
		time.Sleep(time.Second)
	}
	began := time.Now()
	w.Stop(id)
	t.Logf("stopped after %v", time.Since(began).Round(100*time.Millisecond))

	start()
	if !keeps() {
		t.Error("a stop costs the images")
	}
	if got := shell("cat " + layer); got != "hello" {
		t.Errorf("the layer has %q", got)
	}
	if got := shell("ls /var/lib/ate/actors/1"); got != "" {
		t.Errorf("a sandbox that is gone still has %q", got)
	}

	// A crash: nobody knows what is on the disk.
	g, err := w.Guest(id)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := os.FindProcess(g.Current().Pid); err != nil || p.Kill() != nil {
		t.Fatal("cannot end the guest", err)
	}
	for range 100 {
		if g.Status().State == "stopped" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	start()
	if keeps() {
		t.Error("vouches for the files after a crash")
	}
	// Nor is it known after a clean stop, when atelet has not run since.
	w.Stop(id)
	start()
	if keeps() {
		t.Error("vouches for the files that a crash has left")
	}
}
