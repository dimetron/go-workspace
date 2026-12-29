//go:build !windows

package macshell

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/workspace"
)

type conn struct {
	ctx context.Context
	in  chan []byte
	mu  sync.Mutex
	out strings.Builder
}

func (c *conn) Context() context.Context { return c.ctx }
func (c *conn) Send(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out.Write(b)
	return nil
}
func (c *conn) Receive() ([]byte, error) {
	select {
	case b := <-c.in:
		return b, nil
	case <-c.ctx.Done():
		return nil, io.EOF
	}
}

func TestTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	c := &conn{ctx: t.Context(), in: make(chan []byte, 2)}
	c.in <- append([]byte{guest.FrameInput}, "echo at=$(pwd -P) term=$TERM; exit\n"...)
	if err := Terminal(c, nil); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(home)
	if out := c.out.String(); !strings.Contains(out, "at="+real) || !strings.Contains(out, "term=xterm-256color") {
		t.Errorf("%q", out)
	}
}

func TestClosingEndsTheShell(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Terminal(&conn{ctx: ctx, in: make(chan []byte)}, nil) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the shell goes on")
	}
}

func TestLoginShell(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes")
	os.WriteFile(file, nil, 0o600)
	for in, want := range map[string]string{"": "/bin/zsh", "sh": "/bin/zsh", "/bin/bash": "/bin/bash", "/nowhere/fish": "/bin/zsh", file: "/bin/zsh", "/bin": "/bin/zsh"} {
		if got := loginShell(in); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}

func TestEnvironment(t *testing.T) {
	got := environment([]string{"PATH=/bin", "TERM=dumb"})
	if !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "LC_CTYPE=UTF-8") || slices.Contains(got, "TERM=dumb") {
		t.Error(got)
	}
	if got := environment([]string{"LANG=de_DE.UTF-8"}); slices.Contains(got, "LC_CTYPE=UTF-8") {
		t.Error(got)
	}
}

func TestPlaceIsNoWorkspace(t *testing.T) {
	if workspace.WorkspaceID.MatchString(Place) {
		t.Error("a workspace can have this ID")
	}
}
