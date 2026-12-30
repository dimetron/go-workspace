package workspace

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-workspace/app/internal/guest"
)

// TestLiveSnapshots takes a snapshot of a running workspace, duplicates it and
// goes back, and looks at the disk use.
func TestLiveSnapshots(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start two guests")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "snap") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"),
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	if err := w.Start(FirstWorkspace, guest.Settings{Network: "none"}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	sh := func(id, script string) string {
		t.Helper()
		out, err := w.output(ctx, id, "sh", "-c", script)
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return strings.TrimSpace(string(out))
	}
	// Not flushed by the test: that is the job of TakeSnapshot.
	sh(FirstWorkspace, "mkdir /projects/demo; echo one >/projects/demo/f; head -c 30000000 /dev/urandom >/projects/demo/big")
	s, err := w.TakeSnapshot(FirstWorkspace, "one")
	if err != nil || !s.Live {
		t.Fatal(s, err)
	}
	sh(FirstWorkspace, "echo two >/projects/demo/f")
	other, err := w.Duplicate(FirstWorkspace, "Other")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(other.ID, other.Settings); err != nil {
		t.Fatal(err)
	}
	if got := sh(other.ID, "cat /projects/demo/f; echo three >/projects/demo/f"); got != "two" {
		t.Errorf("the copy has %q", got)
	}

	d, err := w.Disk(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.All.Parts, func(b guest.Block) bool { return b.Workspace == FirstWorkspace })
	projects := slices.IndexFunc(d.All.Parts[i].Parts, func(b guest.Block) bool { return b.Kind == "projects" })
	if parts := d.All.Parts[i].Parts[projects].Parts; len(parts) == 0 || parts[0].Name != "demo" || parts[0].Size < 30e6 {
		t.Errorf("%+v", d.All.Parts[i])
	}
	if d.Total < d.Free || d.Free == 0 || d.All.Size < 60e6 {
		t.Errorf("%+v", d)
	}
	r, err := w.Resources()
	if err != nil || len(r.Each) != 2 || r.Each[0].Memory < 20e6 || r.All.Memory <= r.App.Memory {
		t.Errorf("%+v, %v", r, err)
	}
	t.Logf("%+v", r)

	if err := w.RestoreSnapshot(FirstWorkspace, s.ID); err != nil {
		t.Fatal(err)
	}
	if got := sh(FirstWorkspace, "cat /projects/demo/f; stat -c %s /projects/demo/big"); got != "one\n30000000" {
		t.Errorf("restored %q", got)
	}
	if got := sh(other.ID, "cat /projects/demo/f"); got != "three" {
		t.Errorf("the copy has %q now", got)
	}
	if l, err := w.Snapshots(FirstWorkspace); err != nil || len(l) != 2 {
		t.Errorf("%+v, %v", l, err)
	}
}

// TestLiveOldData starts with data in the folder that earlier versions used, and
// with their names of the volumes.
func TestLiveOldData(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "noad") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	open := func(home string) *Workspaces {
		w := New(Config{
			Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir, Home: home,
			File: filepath.Join(dir, "workspaces.json"),
		})
		if err := w.Load(); err != nil {
			t.Fatal(err)
		}
		if err := w.Start(FirstWorkspace, guest.Settings{Network: "none"}); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := open("")
	_, err = w.output(t.Context(), FirstWorkspace, "sh", "-c", "echo kept >/projects/f")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.TakeSnapshot(FirstWorkspace, "old"); err != nil {
		t.Fatal(err)
	}
	g, err := w.Guest(FirstWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	w.StopAll()
	named, _ := filepath.Glob(filepath.Join(g.Volumes(), "go-workspace-*.ext4"))
	if len(named) != 6 {
		t.Fatalf("volumes: %v", named)
	}
	for _, f := range named {
		if err := os.Rename(f, filepath.Join(filepath.Dir(f), strings.Replace(filepath.Base(f), "go-workspace-", "go-wifi-", 1))); err != nil {
			t.Fatal(err)
		}
	}

	w = open(filepath.Join(dir, "home"))
	defer w.StopAll()
	if out, err := w.output(t.Context(), FirstWorkspace, "cat", "/projects/f"); err != nil || string(out) != "kept\n" {
		t.Errorf("%q, %v", out, err)
	}
	if l, err := w.Snapshots(FirstWorkspace); err != nil || len(l) != 1 {
		t.Errorf("%+v, %v", l, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "volumes")); !os.IsNotExist(err) {
		t.Error("the old folder is still there")
	}
}
