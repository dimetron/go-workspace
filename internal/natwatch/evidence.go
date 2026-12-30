package natwatch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"strings"
	"sync"
	"time"
	"weak"

	"z.gfire.dev/gvx/pkg/abi/linux"
	gvcontext "z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/sentry/fsimpl/fuse"
	"z.gfire.dev/gvx/pkg/sentry/kernel"
	"z.gfire.dev/gvx/pkg/sentry/mm"
	"z.gfire.dev/gvx/pkg/sentry/vfs"
	"z.gfire.dev/gvx/pkg/usermem"

	"go-workspace/internal/netwatch"
)

// The guest decides how large its programs are, how many there are, and with a
// file system of its own also how long it takes to read them.
const (
	examineTime  = 10 * time.Second // then a process is reported without the rest
	maxExamining = 64               // processes at the same time
	maxHashing   = 2                // files at the same time
	maxHashed    = 1 << 30          // bytes of a file
	maxKnown     = 1000             // processes, and files
	maxParents   = 6
	maxArguments = 16 << 10 // bytes that are read, more than is shown
)

// examiner collects evidence about processes, away from the path of packets.
type examiner struct {
	mu        sync.Mutex
	processes map[processKey]*netwatch.Process
	files     map[fileKey]*hashing
	examining int
	hashers   chan struct{}
}

// processKey is a run of a program: exec gives a process new memory. The weak
// pointer does not keep it.
type processKey struct {
	memory weak.Pointer[mm.MemoryManager]
	pid    int32
	uid    uint32
	app    string
}

// fileKey is a file with one content. The guest's kernel sets the change time
// with each write, and programs cannot choose it.
type fileKey struct {
	major, minor     uint32
	inode, size      uint64
	modified, change int64
}

type hashing struct {
	done chan struct{}
	sum  string
	err  error
}

// process returns the process of an owner. Its details follow. The caller can
// hold the lock of a socket, so nothing here may wait for the guest.
func (e *examiner) process(by owner) *netwatch.Process {
	app := by.name()
	memory := memoryOf(by.t)
	if memory == nil {
		if app == "" {
			return nil
		}
		return &netwatch.Process{App: app}
	}
	root := by.t.Kernel().RootPIDNamespace()
	p := netwatch.Process{App: app, PID: int32(root.IDOfThreadGroup(by.t.ThreadGroup())), UID: uint32(by.t.Credentials().EffectiveKUID)}
	key := processKey{weak.Make(memory), p.PID, p.UID, app}

	e.mu.Lock()
	known := e.processes[key]
	e.mu.Unlock()
	if p.PID == 0 { // it has just ended
		known = &netwatch.Process{App: app}
	}
	if known != nil {
		memory.DecUsers(by.ctx)
		return known
	}
	seconds, nanos := by.t.StartTime().Unix()
	p.Started = time.Unix(seconds, nanos).UTC()
	for up := by.t.Parent(); up != nil && len(p.Parents) < maxParents; up = up.Parent() {
		if up = up.ThreadGroup().Leader(); up == nil {
			break
		}
		p.Parents = append(p.Parents, netwatch.Parent{PID: int32(root.IDOfThreadGroup(up.ThreadGroup())), App: program(by.ctx, up)})
	}
	out := netwatch.NewProcess(p)

	e.mu.Lock()
	if e.processes == nil {
		e.processes, e.files, e.hashers = map[processKey]*netwatch.Process{}, map[fileKey]*hashing{}, make(chan struct{}, maxHashing)
	}
	if known = e.processes[key]; known == nil && e.examining < maxExamining {
		if len(e.processes) >= maxKnown {
			clear(e.processes)
		}
		e.processes[key] = out
		e.examining++
		e.mu.Unlock()
		go func() {
			if !e.examine(by, memory, out) {
				e.mu.Lock()
				delete(e.processes, key) // its next connection tries again
				e.mu.Unlock()
			}
		}()
		return out
	}
	e.mu.Unlock()
	memory.DecUsers(by.ctx)
	if known != nil {
		return known
	}
	out.Complete(netwatch.Details{File: netwatch.File{Problem: "too many programs at the same time"}})
	return out
}

// examine completes a process in any case, and in time. A part that hangs goes
// on alone, and counts as being examined until it ends. It reports whether all
// was read in time.
func (e *examiner) examine(by owner, memory *mm.MemoryManager, out *netwatch.Process) bool {
	type said struct{ command, container string }
	first, second := make(chan said, 1), make(chan netwatch.File, 1)
	go func() {
		var parts sync.WaitGroup
		parts.Go(func() { first <- said{container: container(by.t), command: command(by.ctx, memory)} })
		parts.Go(func() { second <- e.file(by.ctx, memory) })
		parts.Wait()
		memory.DecUsers(by.ctx)
		e.mu.Lock()
		e.examining--
		e.mu.Unlock()
	}()
	d := netwatch.Details{File: netwatch.File{Problem: "it took too long to read"}}
	late := time.After(examineTime)
	for range 2 {
		select {
		case s := <-first:
			d.Command, d.Container = s.command, s.container
		case d.File = <-second:
		case <-late:
			out.Complete(d)
			return false
		}
	}
	out.Complete(d)
	return true
}

func container(t *kernel.Task) string {
	if id := netwatch.ContainerOf(t.GetCgroup2Entry(nil).Path); id != "" {
		return id
	}
	for _, c := range t.GetCgroupEntries() {
		if id := netwatch.ContainerOf(c.Path); id != "" {
			return id
		}
	}
	return ""
}

func command(ctx gvcontext.Context, memory *mm.MemoryManager) string {
	start, end := memory.ArgvStart(), memory.ArgvEnd()
	if start == 0 || end <= start {
		return ""
	}
	b := make([]byte, min(uint64(end-start), maxArguments))
	n, _ := memory.CopyIn(ctx, start, b, usermem.IOOpts{})
	text := strings.TrimRight(string(b[:n]), "\x00")
	if text == "" {
		return ""
	}
	return netwatch.CommandLine(strings.Split(text, "\x00"))
}

// file describes the executable that the process runs, whatever is at its path.
func (e *examiner) file(ctx gvcontext.Context, memory *mm.MemoryManager) netwatch.File {
	f := memory.Executable()
	if f == nil {
		return netwatch.File{Problem: "it has no file"}
	}
	defer f.DecRef(ctx)
	if f.VirtualDentry().Mount().Filesystem().FilesystemType().Name() == fuse.Name {
		// A program of the guest answers for these files, and can answer
		// differently each time, or never.
		return netwatch.File{Problem: "a program in the workspace provides the file (FUSE)"}
	}
	key, err := stat(ctx, f)
	if err != nil {
		return netwatch.File{Problem: "it cannot be read: " + err.Error()}
	}
	out := netwatch.File{Size: int64(key.size), Modified: time.Unix(0, key.modified).UTC()}
	if key.size > maxHashed {
		out.Problem = "it is larger than 1 GB"
		return out
	}
	if out.SHA256, err = e.hash(key, func() (string, error) { return digest(ctx, f, key) }); err != nil {
		out.SHA256, out.Problem = "", "it cannot be read: "+err.Error()
	}
	return out
}

// hash returns the hash of a file, and reads each content only once.
func (e *examiner) hash(key fileKey, read func() (string, error)) (string, error) {
	e.mu.Lock()
	h := e.files[key]
	if h != nil {
		e.mu.Unlock()
		<-h.done
		return h.sum, h.err
	}
	if len(e.files) >= maxKnown {
		clear(e.files)
	}
	h = &hashing{done: make(chan struct{})}
	e.files[key] = h
	e.mu.Unlock()

	e.hashers <- struct{}{}
	h.sum, h.err = read()
	<-e.hashers
	if h.err != nil {
		e.mu.Lock()
		if e.files[key] == h {
			delete(e.files, key) // the next one tries again
		}
		e.mu.Unlock()
	}
	close(h.done)
	return h.sum, h.err
}

func stat(ctx gvcontext.Context, f *vfs.FileDescription) (fileKey, error) {
	s, err := f.Stat(ctx, vfs.StatOptions{Mask: linux.STATX_BASIC_STATS})
	return fileKey{s.DevMajor, s.DevMinor, s.Ino, s.Size, s.Mtime.ToNsecCapped(), s.Ctime.ToNsecCapped()}, err
}

var errChanged = errors.New("it changed meanwhile")

func digest(ctx gvcontext.Context, f *vfs.FileDescription, before fileKey) (string, error) {
	sum, err := sumOf(func(b []byte, at int64) (int, error) {
		n, err := f.PRead(ctx, usermem.BytesIOSequence(b), at, vfs.ReadOptions{})
		return int(n), err
	}, int64(before.size))
	if err != nil {
		return "", err
	}
	if after, err := stat(ctx, f); err != nil || after != before {
		return "", errors.Join(errChanged, err)
	}
	return sum, nil
}

// sumOf hashes exactly size bytes.
func sumOf(read func(b []byte, at int64) (int, error), size int64) (string, error) {
	var h hash.Hash = sha256.New()
	b := make([]byte, 1<<20)
	for at := int64(0); at < size; {
		n, err := read(b[:min(int64(len(b)), size-at)], at)
		h.Write(b[:n])
		at += int64(n)
		switch {
		case at >= size:
		case err == io.EOF, err == nil && n == 0:
			return "", errChanged // it is shorter than it was
		case err != nil:
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
