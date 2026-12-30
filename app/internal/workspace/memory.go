package workspace

import (
	"os"

	"go-workspace/internal/profile"
)

// MemoryRow is one part of the memory that the app takes from the Mac. Each
// page counts once, unlike in Activity Monitor.
type MemoryRow struct {
	// Kind is linux (the programs in a workspace), kernel (gVisor, which runs
	// them, with its file cache), workspace (both, when they cannot be told
	// apart), helpers (terminals and commands) or app.
	Kind      string `json:"kind"`
	Workspace string `json:"workspace,omitempty"` // the ID
	Count     int    `json:"count"`               // processes
	pageUse
}

// pageUse is memory in bytes, all by its size before compression.
type pageUse struct {
	RAM        int64 `json:"ram"`
	Compressed int64 `json:"compressed"` // or in the swap file: macOS does not tell which
}

func (p *pageUse) add(q pageUse) { p.RAM += q.RAM; p.Compressed += q.Compressed }

// MemoryUse splits the memory of the app and its running workspaces. It is
// empty on systems other than macOS.
func (w *Workspaces) MemoryUse() ([]MemoryRow, error) {
	pids, err := descendants(os.Getpid())
	if err != nil {
		return nil, err
	}
	rows := []MemoryRow{}
	vm := map[int32]bool{}
	for _, s := range w.List() {
		g, err := w.Guest(s.ID)
		if err != nil {
			continue // deleted in the meantime
		}
		p := g.Current()
		if p == nil {
			continue
		}
		pid := int32(p.Pid)
		vm[pid] = true
		heap, _ := profile.HeapAddress(p.ProfileSocket()) // 0 from an older helper
		linux, kernel, ok := pagesOf(pid, heap)
		switch {
		case !ok: // it has ended
		case heap == 0:
			kernel.add(linux)
			rows = append(rows, MemoryRow{"workspace", s.ID, 1, kernel})
		default:
			rows = append(rows, MemoryRow{"linux", s.ID, 1, linux}, MemoryRow{"kernel", s.ID, 1, kernel})
		}
	}
	helpers := MemoryRow{Kind: "helpers"}
	for _, pid := range pids {
		if vm[pid] {
			continue
		}
		if _, use, ok := pagesOf(pid, 0); ok {
			helpers.add(use)
			helpers.Count++
		}
	}
	if helpers.Count > 0 {
		rows = append(rows, helpers)
	}
	if _, use, ok := pagesOf(int32(os.Getpid()), 0); ok {
		rows = append(rows, MemoryRow{"app", "", 1, use})
	}
	return rows, nil
}
