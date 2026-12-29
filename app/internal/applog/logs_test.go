package applog

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunLogKeepsTheNewest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var last *Run
	for i := range keepGuestLogs + 3 {
		l, err := OpenRun("ws")
		if err != nil {
			t.Fatal(err)
		}
		l.Note("run %d", i)
		l.Ended(nil, nil, 0, true)
		last = l
		time.Sleep(2 * time.Millisecond) // the names are times to the millisecond
	}
	dir := filepath.Dir(last.path)
	entries, _ := os.ReadDir(dir)
	var runs []string
	for _, e := range entries {
		if e.Name() != "latest.log" {
			runs = append(runs, e.Name())
		}
	}
	if len(runs) != keepGuestLogs {
		t.Fatalf("%d runs kept, want %d: %v", len(runs), keepGuestLogs, runs)
	}
	if !slices.Contains(runs, filepath.Base(last.path)) {
		t.Fatalf("the newest run %s was removed", last.path)
	}
	b, err := os.ReadFile(filepath.Join(dir, "latest.log"))
	if err != nil || !strings.Contains(string(b), fmt.Sprintf("run %d", keepGuestLogs+2)) {
		t.Fatalf("latest.log does not lead to the newest run: %q, %v", b, err)
	}
}

func TestRunLogStopsAtItsLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	l, err := OpenRun("")
	if err != nil {
		t.Fatal(err)
	}
	l.left = 10
	for range 3 {
		if n, err := l.Write([]byte("0123456789")); n != 10 || err != nil {
			t.Fatalf("Write = %d, %v; the helper must never see an error", n, err)
		}
	}
	l.Ended(nil, nil, 0, false)
	b, _ := os.ReadFile(l.path)
	s := string(b)
	if strings.Count(s, "0123456789") != 1 || strings.Count(s, "is not kept") != 1 || !strings.Contains(s, "guest ended") {
		t.Fatalf("log:\n%s", s)
	}
}

func TestRunLogRecordsTheEnd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	l, _ := OpenRun("ws")
	cmd := exec.Command("/bin/sh", "-c", "kill -SEGV $$")
	err := cmd.Run()
	l.Ended(cmd.ProcessState, err, 1500*time.Millisecond, false)
	b, _ := os.ReadFile(l.path)
	if s := string(b); !strings.Contains(s, "signal: segmentation fault") || !strings.Contains(s, "nobody asked it to") || !strings.Contains(s, "1.5s") {
		t.Fatalf("log:\n%s", s)
	}
}

func TestNilRunLog(t *testing.T) {
	var l *Run
	l.Write([]byte("x"))
	l.Note("x")
	l.Ended(nil, nil, 0, false)
	if l.Where() != "no log" {
		t.Fatal(l.Where())
	}
}

func TestGuestEnv(t *testing.T) {
	t.Setenv("GVX_DEBUG_LOG", "")
	if !slices.Contains(GuestEnv(), "GVX_DEBUG_LOG="+GvxLevel) {
		t.Fatal("the kernel log is not on by default")
	}
	t.Setenv("GVX_DEBUG_LOG", "2")
	env := GuestEnv()
	if slices.Contains(env, "GVX_DEBUG_LOG="+GvxLevel) || !slices.Contains(env, "GVX_DEBUG_LOG=2") {
		t.Fatal("the level the app was started with is not kept")
	}
}

func TestCommandLine(t *testing.T) {
	cmd := exec.Command("/a/go-workspace", "run", "--volume-dir", "/Users/x/Library/Application Support/v", "it's")
	want := `/a/go-workspace run --volume-dir '/Users/x/Library/Application Support/v' 'it'\''s'`
	if got := CommandLine(cmd); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
