package workspace

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
)

func TestSnapshots(t *testing.T) {
	w := New(Config{Cache: t.TempDir(), File: filepath.Join(t.TempDir(), "workspaces.json")})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	g, err := w.Guest(FirstWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	volume := func(g *guest.Guest) string { return filepath.Join(g.Volumes(), "go-wifi-projects.ext4") }
	fill := func(n int) []byte {
		b := make([]byte, n)
		rand.Read(b)
		return b
	}
	is := func(g *guest.Guest, want []byte) {
		t.Helper()
		if got, err := os.ReadFile(volume(g)); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("the data differs: %v", err)
		}
	}
	first, second := fill(4<<20), fill(4<<20)
	if err := os.MkdirAll(g.Volumes(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(volume(g), first, 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := w.TakeSnapshot(FirstWorkspace, " Before the upgrade ")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Before the upgrade" || s.Live {
		t.Errorf("%+v", s)
	}
	list, err := w.Snapshots(FirstWorkspace)
	if err != nil || len(list) != 1 || list[0].Size > 1<<20 {
		t.Errorf("a new snapshot takes space: %+v, %v", list, err)
	}

	// Overwrite in place, as a guest does.
	f, err := os.OpenFile(volume(g), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(second)
	f.Sync()
	f.Close()
	is(g, second)
	for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		if list, _ = w.Snapshots(FirstWorkspace); list[0].Size >= 4<<20 {
			break
		} else if time.Since(start) > 5*time.Second {
			t.Errorf("the old data takes %d bytes", list[0].Size)
			break
		}
	}

	two, err := w.Duplicate(FirstWorkspace, "Second")
	if err != nil {
		t.Fatal(err)
	}
	if two.Settings.Adapter || two.Name != "Second" || two.Settings.Network != "open" {
		t.Errorf("%+v", two)
	}
	copied, _ := w.Guest(two.ID)
	is(copied, second)

	if err := w.RestoreSnapshot(FirstWorkspace, s.ID); err != nil {
		t.Fatal(err)
	}
	is(g, first)
	is(copied, second)
	list, _ = w.Snapshots(FirstWorkspace)
	if len(list) != 2 || list[0].Name != "Before restoring Before the upgrade" {
		t.Fatalf("%+v", list)
	}
	if err := w.RestoreSnapshot(FirstWorkspace, list[0].ID); err != nil { // undo
		t.Fatal(err)
	}
	is(g, second)
	if err := w.DeleteSnapshot(FirstWorkspace, s.ID); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "..", "../volumes", s.ID, "20260101-000000"} {
		if w.DeleteSnapshot(FirstWorkspace, bad) == nil || w.RestoreSnapshot(FirstWorkspace, bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	is(g, second)
	if left, _ := filepath.Glob(filepath.Join(g.Folder, "volumes.*")); left != nil {
		t.Error(left)
	}
}

// TestSnapshotSpace has two snapshots that share data only with each other. It
// counts for neither of them, but deleting both frees it.
func TestSnapshotSpace(t *testing.T) {
	w := New(Config{Cache: t.TempDir(), File: filepath.Join(t.TempDir(), "workspaces.json")})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	if s, err := w.SnapshotSpace(); err != nil || s.Count != 0 || s.Size != 0 {
		t.Fatalf("without snapshots: %+v, %v", s, err)
	}
	g, err := w.Guest(FirstWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(g.Volumes(), 0o700); err != nil {
		t.Fatal(err)
	}
	const size = 4 << 20
	write := func() {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(g.Volumes(), "go-wifi-docker.ext4"), os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b := make([]byte, size)
		rand.Read(b)
		if _, err := f.Write(b); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	about := func(got, want int64) bool { return got >= want-size/8 && got <= want+size/8 }
	check := func(count int, total int64) SnapshotSpace {
		t.Helper()
		s, err := w.SnapshotSpace()
		if err != nil || s.Count != count || !about(s.Size, total) || len(s.Each) != 1 || !about(s.Each[0].Size, total) {
			t.Fatalf("want %d with %d bytes: %+v, %v", count, total, s, err)
		}
		return s
	}
	write()
	first, err := w.TakeSnapshot(FirstWorkspace, "one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.TakeSnapshot(FirstWorkspace, "two")
	if err != nil {
		t.Fatal(err)
	}
	check(2, 0)
	write()
	s := check(2, size)
	for _, id := range []string{first.ID, second.ID} {
		if !about(s.Each[0].Held[id], size) {
			t.Errorf("%s holds %d", id, s.Each[0].Held[id])
		}
	}
	list, _ := w.Snapshots(FirstWorkspace)
	for _, one := range list {
		if one.Size > size/8 {
			t.Errorf("deleting only %s would free %d", one.Name, one.Size)
		}
	}
	b := guest.Block{}
	addShared(&b, FirstWorkspace, s)
	if !about(b.Size, size) || b.Parts[0].Parts[0].Name != "Shared by snapshots" {
		t.Errorf("on the map: %+v", b)
	}
	if err := w.DeleteSnapshot(FirstWorkspace, first.ID); err != nil {
		t.Fatal(err)
	}
	check(1, size)
	// A duplicate that still uses the old data: deleting would free nothing.
	if err := w.RestoreSnapshot(FirstWorkspace, second.ID); err != nil {
		t.Fatal(err)
	}
	check(2, size) // now the newer data is only in the snapshot from before the restore
}

func TestDuplicateNeedsAName(t *testing.T) {
	w := New(Config{Cache: t.TempDir(), File: filepath.Join(t.TempDir(), "workspaces.json")})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Duplicate(FirstWorkspace, "main"); err == nil || len(w.List()) != 1 {
		t.Error("made a second workspace with the same name")
	}
}
