package workspace

import (
	"context"
	"fmt"
	"log"
	"os"
	"path"
	"slices"
	"sync"
	"time"

	"go-workspace/app/internal/guest"
)

// Shares lists the folders of the Mac in a workspace.
func (w *Workspaces) Shares(id string) ([]guest.Share, error) {
	g, err := w.Guest(id)
	if err != nil {
		return nil, err
	}
	return g.ShareProblems(w.shares(id)), nil
}

func (w *Workspaces) shares(id string) []guest.Share {
	w.mu.Lock()
	defer w.mu.Unlock()
	if i := w.index(id); i >= 0 {
		return append([]guest.Share{}, w.list[i].Shares...)
	}
	return []guest.Share{}
}

// change edits the list of a workspace and saves it.
func (w *Workspaces) change(id string, edit func([]guest.Share) []guest.Share) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	if i < 0 {
		return ErrNoWorkspace
	}
	old := w.list[i].Shares
	w.list[i].Shares = edit(slices.Clone(old))
	err := w.save()
	if err != nil {
		w.list[i].Shares = old
	}
	return err
}

// clean writes a path of the Mac as the list of shared folders has it.
func clean(name string) string { return path.Clean(guest.GuestPath(name)) }

// Share lets a workspace use a folder of the Mac, at once and for later starts.
func (w *Workspaces) Share(ctx context.Context, id, path string, readOnly bool) error {
	path = clean(path)
	if err := guest.CanShare(path); err != nil {
		return err
	}
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	s := guest.Share{Path: path, ReadOnly: readOnly}
	err = g.AddShare(ctx, s, func() error {
		return w.change(id, func(l []guest.Share) []guest.Share {
			return append(slices.DeleteFunc(l, func(o guest.Share) bool { return o.Path == path }), s)
		})
	})
	w.Emit("shares", State{Workspace: id})
	if err == nil {
		log.Printf("workspace %s: %s is shared (read only: %t)", id, path, readOnly)
	}
	return err
}

// Unshare takes a folder of the Mac away from a workspace.
func (w *Workspaces) Unshare(ctx context.Context, id, path string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	path = clean(path)
	err = g.RemoveShare(ctx, path, func() error {
		return w.change(id, func(l []guest.Share) []guest.Share {
			return slices.DeleteFunc(l, func(s guest.Share) bool { return s.Path == path })
		})
	})
	w.Emit("shares", State{Workspace: id})
	if err == nil {
		log.Printf("workspace %s: %s is not shared any more", id, path)
	}
	return err
}

// ChooseShare asks for a folder of the Mac in a window of macOS and shares it.
func (w *Workspaces) ChooseShare(ctx context.Context, id string) error {
	path, err := w.Choose()
	if err != nil || path == "" {
		return err
	}
	return w.Share(ctx, id, path, false)
}

// folderFor chooses what to share for a path that a container uses: the folder
// of the project if it is in there, or else the path. A file, and something that
// Docker still has to create, need the folder around them.
func folderFor(source, project string) string {
	dir := source
	if project = clean(project); guest.OnMac(project) && guest.Within(source, project) && guest.CanShare(project) == nil {
		dir = project
	}
	for {
		if info, err := os.Stat(guest.HostPath(dir)); err == nil && info.IsDir() || path.Dir(dir) == dir {
			return dir
		}
		dir = path.Dir(dir)
	}
}

// asking keeps the questions to one at a time, and remembers a No for a moment,
// because Compose asks for each container.
type asking struct {
	sync.Mutex
	refused map[string]time.Time
}

const refusalLasts = 20 * time.Second

// need shares what a container needs, if the user agrees.
func (w *Workspaces) need(ctx context.Context, id string, sources []string, project string) error {
	w.asking.Lock()
	defer w.asking.Unlock()
	for _, source := range sources {
		list, err := w.Shares(id)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(list, func(s guest.Share) bool { return guest.Within(source, s.Path) }); i >= 0 {
			// It was not there when the workspace started, such as a disk that was
			// not plugged in. Docker would use an empty folder in its place.
			if s := list[i]; s.Problem != "" {
				if err := w.Share(ctx, id, s.Path, s.ReadOnly); err != nil {
					return err
				}
			}
			continue
		}
		dir := folderFor(source, project)
		if err := guest.CanShare(dir); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		refusal := fmt.Errorf("the workspace may not use %s of %s; to allow it: go-workspace workspace share %s '%s'", dir, guest.HostName, id, dir)
		key := id + "\x00" + dir
		if time.Since(w.asking.refused[key]) < refusalLasts {
			return refusal
		}
		s, err := w.Named(id)
		if err != nil {
			return err
		}
		if w.Ask == nil || !w.Ask(s.Name, dir) {
			if w.asking.refused == nil {
				w.asking.refused = map[string]time.Time{}
			}
			w.asking.refused[key] = time.Now()
			log.Printf("workspace %s: %s was not shared: nobody allowed it", id, dir)
			return refusal
		}
		if err := w.Share(ctx, id, dir, false); err != nil {
			return err
		}
	}
	return nil
}
