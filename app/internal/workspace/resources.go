package workspace

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Resources is what the app and its workspaces take from the Mac right now.
type Resources struct {
	Cores int            `json:"cores"`
	Total int64          `json:"total"` // the memory of the Mac
	All   ProcessUse     `json:"all"`
	App   ProcessUse     `json:"app"` // the app itself, terminals and helpers
	Each  []WorkspaceUse `json:"each"`
	Items []Item         `json:"items"` // every process of the app, one row each
}

// Item is one process that the app started, for the lists of the screen.
type Item struct {
	PID int32 `json:"pid"`
	// Name says what it is: the workspace itself, a terminal, a command that
	// runs in a workspace, or the app.
	Name string `json:"name"`
	// Kind is workspace, terminal, command, helper or app.
	Kind      string `json:"kind"`
	Workspace string `json:"workspace,omitempty"` // the ID, when it belongs to one
	ProcessUse
}

// ProcessUse counts the processor like Activity Monitor.
type ProcessUse struct {
	CPU    float64 `json:"cpu"`    // percent of one core
	Memory int64   `json:"memory"` // bytes, see memoryOf
}

// WorkspaceUse is the use of one running workspace.
type WorkspaceUse struct {
	Workspace string `json:"workspace"`
	ProcessUse
}

func (u *ProcessUse) add(v ProcessUse) { u.CPU += v.CPU; u.Memory += v.Memory }

// meter turns the processor time of processes into a load.
type meter struct {
	mu   sync.Mutex
	last map[int32]sample
	real map[int32]realMemory
}

type sample struct {
	busy time.Duration
	at   time.Time
}

// measure returns the use of each process. The load is that since the last
// call, or since the process started.
func (m *meter) measure(pids []int32) (map[int32]ProcessUse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	uses, samples := map[int32]ProcessUse{}, map[int32]sample{}
	for _, pid := range pids {
		busy, footprint, err := processUse(pid)
		if err != nil {
			return nil, err
		}
		if footprint < 0 {
			continue // it has ended
		}
		now := sample{busy, time.Now()}
		u := ProcessUse{Memory: m.memoryOf(pid, footprint)}
		if old, ok := m.last[pid]; ok && now.at.After(old.at) && now.busy >= old.busy {
			u.CPU = 100 * float64(now.busy-old.busy) / float64(now.at.Sub(old.at))
		}
		uses[pid], samples[pid] = u, now
	}
	m.last = samples
	maps.DeleteFunc(m.real, func(pid int32, _ realMemory) bool { _, ok := samples[pid]; return !ok })
	return uses, nil
}

// realMemory is what the regions of a large process added up to.
type realMemory struct {
	bytes int64
	at    time.Time
}

const (
	largeProcess = 256 << 20
	recount      = 10 * time.Second
)

// memoryOf returns the memory that a process takes from the Mac. That is the
// footprint, the number of Activity Monitor, except for a workspace: macOS adds
// the memory of the Linux programs to it twice, once for the helper and once for
// the virtual machine that maps the same pages. The regions of the process have
// each page once. Reading them takes a while, so it is for large processes only
// and not on each call.
func (m *meter) memoryOf(pid int32, footprint int64) int64 {
	if footprint < largeProcess {
		delete(m.real, pid)
		return footprint
	}
	old, ok := m.real[pid]
	if !ok || time.Since(old.at) > recount {
		n := regionMemory(pid)
		if n == 0 {
			return footprint
		}
		if m.real == nil {
			m.real = map[int32]realMemory{}
		}
		old = realMemory{n, time.Now()}
		m.real[pid] = old
	}
	return min(old.bytes, footprint)
}

// descendants lists the children of pid, their children and so on. It stops at
// a few levels and a few hundred processes, so that it stays cheap.
func descendants(pid int) ([]int32, error) {
	var all []int32
	level := []int32{int32(pid)}
	for depth := 0; depth < 4 && len(level) > 0 && len(all) < 300; depth++ {
		var next []int32
		for _, p := range level {
			kids, err := children(int(p))
			if err != nil {
				return nil, err
			}
			next = append(next, kids...)
		}
		all = append(all, next...)
		level = next
	}
	return all, nil
}

// describe says what a process of the app is. sockets maps the control socket
// of each running workspace to its ID.
func describe(args []string, sockets map[string]string) (name, kind, workspace string) {
	if len(args) == 0 {
		return "process", "helper", ""
	}
	name = filepath.Base(args[0])
	if shell, ok := strings.CutPrefix(name, "-"); ok { // a login shell of the Mac
		return shell, "terminal", ""
	}
	if len(args) < 2 {
		return name, "helper", ""
	}
	for i, a := range args {
		if a == "-S" && i+1 < len(args) {
			workspace = sockets[args[i+1]]
		}
	}
	switch args[1] {
	case "exec":
		if slices.Contains(args, "-t") {
			return "terminal", "terminal", workspace
		}
		// Show the command that runs in the workspace.
		rest := args[2:]
		if at := slices.Index(rest, "--"); at >= 0 {
			rest = rest[at+1:]
		}
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			return filepath.Base(rest[0]), "command", workspace
		}
		return "exec", "command", workspace
	case "run":
		return "go-workspace run", "helper", workspace
	}
	return name + " " + args[1], "helper", workspace
}

// Resources measures the app and each running workspace. The part of the window
// that macOS runs as a WebKit process of its own is not included.
func (w *Workspaces) Resources() (Resources, error) {
	self := int32(os.Getpid())
	pids, err := descendants(os.Getpid())
	if err != nil {
		return Resources{}, err
	}
	uses, err := w.meter.measure(append(pids, self))
	if err != nil {
		return Resources{}, err
	}
	u := Resources{Cores: runtime.NumCPU(), Total: macMemory(), Each: []WorkspaceUse{}, Items: []Item{}}
	vm := map[int32]string{}       // the process of a workspace, by pid
	sockets := map[string]string{} // the control socket of a workspace, by path
	names := map[string]string{}
	for _, s := range w.List() {
		g, err := w.Guest(s.ID)
		if err != nil {
			continue // deleted in the meantime
		}
		names[s.ID] = s.Name
		if p := g.Current(); p != nil {
			vm[int32(p.Pid)] = s.ID
			sockets[p.Socket()] = s.ID
		}
	}
	// On Linux, the programs of a workspace are processes below its own.
	below := map[int32]string{}
	for pid, id := range vm {
		inside, _ := descendants(int(pid))
		for _, p := range inside {
			below[p] = id
		}
	}
	// A workspace process counts for its workspace. Everything else, the app
	// itself and every helper below it, counts as the app.
	for _, pid := range append([]int32{self}, pids...) {
		use, ok := uses[pid]
		if !ok {
			continue // it has ended
		}
		if id := below[pid]; id != "" {
			if i := slices.IndexFunc(u.Each, func(e WorkspaceUse) bool { return e.Workspace == id }); i >= 0 {
				u.Each[i].add(use)
				u.All.add(use)
			}
			continue
		}
		item := Item{PID: pid, ProcessUse: use}
		if id, isVM := vm[pid]; isVM {
			item.Name, item.Kind, item.Workspace = names[id], "workspace", id
			u.Each = append(u.Each, WorkspaceUse{id, use})
			u.All.add(use)
		} else {
			if pid == self {
				item.Name, item.Kind = "go-workspace app", "app"
			} else {
				item.Name, item.Kind, item.Workspace = describe(arguments(pid), sockets)
			}
			u.App.add(use)
		}
		u.Items = append(u.Items, item)
	}
	u.All.add(u.App)
	return u, nil
}
