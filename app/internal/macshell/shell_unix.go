//go:build unix

package macshell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func shell(ctx context.Context) *exec.Cmd {
	program := loginShell(os.Getenv("SHELL"))
	cmd := exec.CommandContext(ctx, program)
	cmd.Args = []string{"-" + filepath.Base(program)} // the sign of a login shell
	// A shell that is hung up on still saves its history.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGHUP) }
	return cmd
}

// loginShell is the one that the user chose, or that of a new Mac, or what a
// server has.
func loginShell(chosen string) string {
	if s, err := os.Stat(chosen); filepath.IsAbs(chosen) && err == nil && s.Mode().IsRegular() && s.Mode()&0o111 != 0 {
		return chosen
	}
	for _, s := range []string{"/bin/zsh", "/bin/bash"} {
		if _, err := os.Stat(s); err == nil {
			return s
		}
	}
	return "/bin/sh"
}
