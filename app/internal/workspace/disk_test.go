package workspace

import (
	"archive/tar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOldSystems(t *testing.T) {
	dir := t.TempDir()
	w := New(Config{Cache: dir, Image: filepath.Join(dir, "image.tar")})
	used, old := strings.Repeat("a", 64), strings.Repeat("b", 64)
	f, _ := os.Create(w.Image)
	tw := tar.NewWriter(f)
	manifest := `{"layers":[{"digest":"sha256:` + used + `"}]}`
	tw.WriteHeader(&tar.Header{Name: "blobs/x", Size: int64(len(manifest)), Mode: 0o600})
	tw.Write([]byte(manifest))
	tw.Close()
	f.Close()
	for _, name := range []string{used + ".erofs", old + ".erofs", old + ".erofs.id", "docker.sock", "kubeconfig.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, 8192), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := w.systemImages()
	if err != nil || len(b.Parts) != 2 || b.Parts[0].Clean != "old-systems" || b.Parts[0].Size != 2*b.Parts[1].Size {
		t.Errorf("%+v, %v", b, err)
	}
	if err := w.CleanUp(t.Context(), "", "old-systems"); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 4 {
		t.Error(left)
	}
	os.WriteFile(w.Image, nil, 0o600)
	if w.removeOldSystems() == nil {
		t.Error("deleted systems without knowing which one is in use")
	}
}

func TestMeter(t *testing.T) {
	busy := exec.Command("/bin/sh", "-c", "while :; do :; done")
	if err := busy.Start(); err != nil {
		t.Fatal(err)
	}
	defer busy.Wait()
	defer busy.Process.Kill()
	pids, err := children(os.Getpid())
	if err != nil || len(pids) != 1 || int(pids[0]) != busy.Process.Pid {
		t.Fatalf("children: %v, %v", pids, err)
	}
	var m meter
	if _, err := m.measure(append(pids, 99999999)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	uses, err := m.measure(pids)
	if u := uses[pids[0]]; err != nil || u.CPU < 5 || u.CPU > 110 || u.Memory < 100<<10 || u.Memory > 100<<20 {
		t.Errorf("%+v, %v", uses, err)
	}
	if macMemory() < 1<<30 {
		t.Error("memory of the Mac:", macMemory())
	}
}
