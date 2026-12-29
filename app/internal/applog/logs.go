// Package applog writes the log of the app, and one log for each start of a guest.
package applog

import (
	"cmp"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// What the app and its guests say is kept in ~/Library/Logs/go-workspace, and on
// Linux in ~/.local/state/go-workspace:
//
//	app.log                       the app itself, its panics included
//	guests/WORKSPACE/TIME.log     one run of a guest: gvx's kernel log, the
//	                              helper's errors, and how the run ended
//	guests/WORKSPACE/latest.log   a link to the newest of them
//
// A guest that dies takes its explanation with it unless it is on disk: the
// window keeps only the last line.
const (
	keepGuestLogs = 10        // runs of each workspace
	maxGuestLog   = 256 << 20 // the rest of a run is dropped, with a note
	maxAppLog     = 16 << 20  // app.log moves to app.log.1 at start beyond this
)

// GvxLevel is passed to the helper as GVX_DEBUG_LOG unless the app was
// started with one. 1 prints gvx's kernel log: why process 1 ended, and the
// watchdog's stuck-task reports. It adds a few lines a run. 2 adds debug
// lines, GVX_STRACE every system call; set them with launchctl setenv.
const GvxLevel = "1"

func logDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "go-workspace-logs")
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(cmp.Or(os.Getenv("LOCALAPPDATA"), filepath.Join(home, "AppData", "Local")), "go-workspace", "logs")
	}
	if runtime.GOOS != "darwin" {
		return filepath.Join(cmp.Or(os.Getenv("XDG_STATE_HOME"), filepath.Join(home, ".local", "state")), "go-workspace")
	}
	return filepath.Join(home, "Library", "Logs", "go-workspace")
}

// Start sends the log package to app.log. Started from Finder, the app
// has no terminal, so file descriptor 2 goes there as well: Go panics and the
// messages of Wails are written to it directly.
func Start() {
	dir := logDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Print("log folder: ", err)
		return
	}
	path := filepath.Join(dir, "app.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxAppLog {
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Print("app log: ", err)
		return
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if fi, err := os.Stderr.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		log.SetOutput(io.MultiWriter(os.Stderr, f)) // a terminal: show it there too
	} else if err := dup2(int(f.Fd()), 2); err == nil {
		log.SetOutput(os.Stderr)
	} else {
		log.SetOutput(f)
	}
	exe, _ := os.Executable()
	log.Printf("go-workspace started: pid %d, %s", os.Getpid(), exe)
}

// GuestEnv is the environment of a guest's helper.
func GuestEnv() []string {
	env := os.Environ()
	if os.Getenv("GVX_DEBUG_LOG") == "" {
		env = append(env, "GVX_DEBUG_LOG="+GvxLevel)
	}
	return env
}

// Run is the file of one run of a guest. Its methods do nothing on nil, so
// a guest still starts when its log cannot be written.
type Run struct {
	path string

	mu      sync.Mutex
	f       *os.File
	left    int64 // bytes that may still be written
	dropped bool
}

// OpenRun starts a new file for a run of the guest of workspace id and
// removes the oldest beyond keepGuestLogs.
func OpenRun(id string) (*Run, error) {
	dir := filepath.Join(logDir(), "guests", cmp.Or(id, "default"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, time.Now().Format("20060102-150405.000")+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	latest := filepath.Join(dir, "latest.log")
	os.Remove(latest)
	if os.Symlink(filepath.Base(path), latest) != nil {
		os.Link(path, latest) // Windows lets only administrators make the other kind
	}
	pruneRunLogs(dir)
	return &Run{path: path, f: f, left: maxGuestLog}, nil
}

func pruneRunLogs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var runs []string
	for _, e := range entries {
		if n := e.Name(); e.Type().IsRegular() && strings.HasSuffix(n, ".log") {
			runs = append(runs, n)
		}
	}
	slices.Sort(runs) // the names are times
	for _, n := range runs[:max(0, len(runs)-keepGuestLogs)] {
		os.Remove(filepath.Join(dir, n))
	}
}

// Write takes the helper's standard error.
func (l *Run) Write(b []byte) (int, error) {
	if l == nil {
		return len(b), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.left <= 0 {
		if !l.dropped {
			l.dropped = true
			fmt.Fprintf(l.f, "\n[go-workspace %s] the log reached %d MiB; the rest of this run is not kept\n", stamp(), maxGuestLog>>20)
		}
		return len(b), nil
	}
	n := int64(len(b))
	if n > l.left {
		n = l.left
	}
	l.f.Write(b[:n])
	l.left -= n
	return len(b), nil
}

// Note adds a line of the app's own, marked so it stands out from gvx's. It
// is written even after the limit.
func (l *Run) Note(format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.f, "[go-workspace %s] %s\n", stamp(), fmt.Sprintf(format, args...))
}

// Ended records how the run ended and closes the file.
func (l *Run) Ended(state *os.ProcessState, err error, ran time.Duration, asked bool) {
	if l == nil {
		return
	}
	how := "the helper could not be waited for: " + fmt.Sprint(err)
	if state != nil {
		how = state.String() // "exit status 1", "signal: killed"
		if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.CoreDump() {
			how += " (core dumped)"
		}
	}
	why := "nobody asked it to"
	if asked {
		why = "the app stopped it"
	}
	l.Note("guest ended after %s: %s; %s", ran.Round(time.Millisecond), how, why)
	l.mu.Lock()
	l.f.Close()
	l.mu.Unlock()
}

func (l *Run) Where() string {
	if l == nil {
		return "no log"
	}
	return l.path
}

func stamp() string { return time.Now().Format("2006-01-02 15:04:05.000") }

// CommandLine shows a command so that it can be pasted into a shell.
func CommandLine(cmd *exec.Cmd) string {
	quoted := make([]string, len(cmd.Args))
	for i, a := range cmd.Args {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`*?[]{}()<>|&;#~") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		quoted[i] = a
	}
	return strings.Join(quoted, " ")
}
