package guest

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotBeforeUpdate(t *testing.T) {
	dir := t.TempDir()
	g := New(Config{Folder: dir, Image: filepath.Join(dir, "image.tar")}, Net{})
	image := func(layer string) {
		f, err := os.Create(g.Image)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		tw := tar.NewWriter(f)
		manifest := `{"layers":[{"digest":"sha256:` + layer + `"}]}`
		tw.WriteHeader(&tar.Header{Name: "m", Size: int64(len(manifest)), Mode: 0o600})
		tw.Write([]byte(manifest))
		tw.Close()
	}
	start := func(want int) {
		t.Helper()
		if err := g.beforeUpdate(); err != nil {
			t.Fatal(err)
		}
		if l, err := g.Snapshots(); err != nil || len(l) != want {
			t.Fatalf("%+v, %v; want %d", l, err, want)
		}
	}
	image("a")
	os.Mkdir(g.Volumes(), 0o700)
	start(0) // a new workspace has nothing to lose
	os.WriteFile(filepath.Join(g.Volumes(), "x.ext4"), []byte("data"), 0o600)
	start(0)
	image("b")
	start(1)
	start(1)
	if _, err := g.TakeSnapshot("mine"); err != nil {
		t.Fatal(err)
	}
	image("c")
	start(2) // the one of the user, and the newest one of an update
}
