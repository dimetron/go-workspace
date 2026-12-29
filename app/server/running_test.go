//go:build linux

package main

import (
	"path/filepath"
	"testing"
)

func TestRunning(t *testing.T) {
	file := filepath.Join(t.TempDir(), "running.json")
	r := &running{file: file}
	if len(r.load()) != 0 {
		t.Error("something ran")
	}
	r.note("a", "starting")
	r.note("a", "running")
	r.note("b", "running")
	r.note("b", "stopped") // by the user
	r.freeze()
	r.note("a", "stopped") // because the server ends
	if got := (&running{file: file}).load(); len(got) != 1 || !got["a"] {
		t.Errorf("%v", got)
	}
}
