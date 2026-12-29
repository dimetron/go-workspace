package guest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The copies in snapshots must be exact, with the holes and the data after them.
func TestCloneFile(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	f, err := os.Create(from)
	if err != nil {
		t.Fatal(err)
	}
	part := bytes.Repeat([]byte("data"), 300_000)
	for _, at := range []int64{0, 40 << 20, 90 << 20} {
		if _, err := f.WriteAt(part, at); err != nil {
			t.Fatal(err)
		}
	}
	f.Truncate(200 << 20)
	f.Sync()
	f.Close()
	if err := cloneFile(from, to); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(from)
	b, _ := os.ReadFile(to)
	if !bytes.Equal(a, b) {
		t.Fatal("the copy differs")
	}
	if n := Allocated(to); n > 20<<20 {
		t.Errorf("the holes take %d bytes", n)
	}
	if cloneFile(from, to) == nil {
		t.Error("a file was overwritten")
	}
	if e, err := fileExtents(to); err != nil || Union(e).Outside(nil) < 3_600_000 {
		t.Errorf("extents: %v %v", e, err)
	}
	if err := exchange(from, dir+"/missing"); err == nil {
		t.Error("exchanged with nothing")
	}
	os.WriteFile(dir+"/c", []byte("c"), 0o600)
	if err := exchange(from, dir+"/c"); err != nil {
		t.Fatal(err)
	}
	if c, _ := os.ReadFile(from); string(c) != "c" {
		t.Error("not exchanged")
	}
}
