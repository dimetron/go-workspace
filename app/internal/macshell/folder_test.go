package macshell

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFolder(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	cmd := exec.Command("sleep", "10")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	shells.Store("t1", cmd.Process.Pid)
	defer shells.Delete("t1")
	if got, err := Folder("t1"); err != nil || got != dir {
		t.Error(got, err)
	}
	if _, err := Folder("t2"); err == nil {
		t.Error("found a terminal that is not there")
	}
}
