//go:build !windows

package files

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestMac(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := &Mac{}
	path := filepath.Join(home, "b.sh")
	if err := os.WriteFile(path, []byte("one\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(home, "sub"), 0o755)
	os.Symlink("sub", filepath.Join(home, "a-link"))
	os.Symlink("b.sh", filepath.Join(home, "to-b"))
	f, err := m.List("")
	if err != nil || f.Path != home || len(f.Entries) != 4 || f.Entries[0] != (Entry{Name: "a-link", Dir: true}) || f.Entries[1].Name != "sub" || f.Entries[2] != (Entry{Name: "b.sh"}) {
		t.Fatal(f, err)
	}

	got, err := m.Load("~/to-b")
	if err != nil || got.Text != "one\n" {
		t.Fatal(got, err)
	}
	next, err := m.Save("~/to-b", "two\n", got.Version)
	if err != nil {
		t.Fatal(err)
	}
	// A link stays a link, and the file keeps its rights.
	if s, _ := os.Lstat(filepath.Join(home, "to-b")); s.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if s, _ := os.Stat(path); s.Mode().Perm() != 0o750 {
		t.Error(s.Mode())
	}
	if _, err := m.Save(path, "three", got.Version); !errors.Is(err, ErrChanged) {
		t.Error("wrote over a change:", err)
	}
	if _, err := m.Save(path, "three", ""); err == nil {
		t.Error("made a file that was there")
	}
	if got, _ := m.Load(path); got.Text != "two\n" || got.Version != next {
		t.Error(got, next)
	}
	if v, err := m.Save("~/new", "x", ""); err != nil || v != Version([]byte("x")) {
		t.Error(v, err)
	}

	syscall.Mkfifo(filepath.Join(home, "pipe"), 0o600)
	os.WriteFile(filepath.Join(home, "binary"), []byte{1, 0, 2}, 0o600)
	os.WriteFile(filepath.Join(home, "large"), []byte(strings.Repeat("x", MaxText+1)), 0o600)
	for _, p := range []string{"~/pipe", "~/binary", "~/large", "~/none", "~/sub", "relative"} {
		if _, err := m.Load(p); err == nil {
			t.Error("loaded", p)
		}
	}
	if b, err := m.Bytes("~/large"); err != nil || len(b) != MaxText+1 {
		t.Error(len(b), err)
	}
}

func TestNewFolderAndDelete(t *testing.T) {
	m, home := &Mac{}, t.TempDir()
	t.Setenv("HOME", home)
	for _, bad := range []string{"", "~", "/", "/nothing/here", "~/..", "x"} {
		if err := m.Delete(bad); err == nil {
			t.Errorf("%q was deleted", bad)
		}
	}
	dir := filepath.Join(home, "gw-test-delete-me")
	if err := m.NewFolder(dir); err != nil {
		t.Fatal(err)
	}
	if err := m.NewFolder(dir); err == nil {
		t.Error("made twice")
	}
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		return // it would go to the real trash
	}
	if home, err := user.Current(); err == nil {
		defer os.Remove(filepath.Join(home.HomeDir, ".Trash", filepath.Base(dir)))
	}
	if err := m.Delete(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Error("still there")
	}
}

func TestRename(t *testing.T) {
	m, home := &Mac{}, t.TempDir()
	t.Setenv("HOME", home)
	at := func(name string) string { return filepath.Join(home, name) }
	os.WriteFile(at("a.txt"), []byte("a"), 0o600)
	os.WriteFile(at("b.txt"), []byte("b"), 0o600)
	os.Link(at("a.txt"), at("linked"))
	for _, bad := range [][2]string{{"a.txt", "b.txt"}, {"a.txt", "linked"}, {"a.txt", ""}, {"a.txt", ".."}, {"a.txt", "x/y"}, {"none", "c"}, {"", "c"}} {
		if err := m.Rename(at(bad[0]), bad[1]); err == nil {
			t.Errorf("%q was renamed to %q", bad[0], bad[1])
		}
	}
	for _, step := range [][2]string{{"a.txt", "A.txt"}, {"A.txt", "c d.md"}} {
		if err := m.Rename(at(step[0]), step[1]); err != nil {
			t.Fatal(step, err)
		}
	}
	if b, _ := os.ReadFile(at("c d.md")); string(b) != "a" {
		t.Errorf("%q", b)
	}
	if b, _ := os.ReadFile(at("b.txt")); string(b) != "b" {
		t.Errorf("the other file has %q", b)
	}
}
