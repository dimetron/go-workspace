package workspace

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"go-workspace/app/internal/guest"
)

// Snapshots lists the snapshots of a workspace, the newest first.
func (w *Workspaces) Snapshots(id string) ([]guest.Snapshot, error) {
	g, err := w.Guest(id)
	if err != nil {
		return nil, err
	}
	return g.Snapshots()
}

// SnapshotSpace is what the snapshots of this Mac hold on its disk.
type SnapshotSpace struct {
	Size  int64            `json:"size"` // what deleting all of them would free
	Count int              `json:"count"`
	Each  []SnapshotsSpace `json:"each"` // the workspaces that have any
}

// SnapshotsSpace is about the snapshots of one workspace.
type SnapshotsSpace struct {
	Workspace string `json:"workspace"`
	Size      int64  `json:"size"`
	Count     int    `json:"count"`
	// Held is what each snapshot has that no workspace has any more. Snapshots
	// can share it, so deleting one can free less: see guest.Snapshot.
	Held map[string]int64 `json:"held"`
}

// SnapshotSpace measures all snapshots. It reads where each volume is on the
// disk, which takes about a second for 25 GB.
func (w *Workspaces) SnapshotSpace() (SnapshotSpace, error) {
	w.measuring.Lock()
	defer w.measuring.Unlock()
	all := SnapshotSpace{Each: []SnapshotsSpace{}}
	type taken struct {
		workspace string
		held      map[string]guest.Extents
	}
	var found []taken
	var folders []string
	for _, s := range w.List() {
		g, err := w.Guest(s.ID)
		if err != nil {
			continue // deleted in the meantime
		}
		folders = append(folders, g.Volumes())
		list, err := g.Snapshots()
		if err != nil {
			return all, err
		}
		t := taken{s.ID, map[string]guest.Extents{}}
		for _, one := range list {
			e, err := g.SnapshotExtents(one.ID)
			if err != nil {
				continue // deleted in the meantime
			}
			t.held[one.ID] = guest.Union(e)
		}
		if len(t.held) > 0 {
			found = append(found, t)
		}
	}
	if len(found) == 0 {
		return all, nil
	}
	// A duplicate can still use what the workspace itself has changed.
	var live []guest.Extents
	for _, f := range folders {
		e, err := guest.VolumeExtents(f)
		if err != nil {
			return all, err
		}
		live = append(live, e)
	}
	used := guest.Union(live...)
	var every []guest.Extents
	for _, t := range found {
		one := SnapshotsSpace{Workspace: t.workspace, Count: len(t.held), Held: map[string]int64{}}
		for id, e := range t.held {
			one.Held[id] = e.Outside(used)
		}
		mine := guest.Union(slices.Collect(maps.Values(t.held))...)
		one.Size = mine.Outside(used)
		every = append(every, mine)
		all.Count += one.Count
		all.Each = append(all.Each, one)
	}
	all.Size = guest.Union(every...).Outside(used)
	return all, nil
}

// TakeSnapshot copies the data of a workspace.
func (w *Workspaces) TakeSnapshot(id, name string) (guest.Snapshot, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Snapshot{}, err
	}
	return g.TakeSnapshot(name)
}

// RestoreSnapshot replaces the data of a workspace, and starts it again if it
// was running.
func (w *Workspaces) RestoreSnapshot(id, snapshot string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	was := g.Status().State
	if err := g.RestoreSnapshot(snapshot); err != nil || was == "stopped" {
		return err
	}
	w.mu.Lock()
	i := w.index(id)
	if i < 0 {
		w.mu.Unlock()
		return ErrNoWorkspace
	}
	s := w.list[i].Settings
	w.mu.Unlock()
	return w.Start(id, s)
}

// DeleteSnapshot deletes a snapshot of a workspace.
func (w *Workspaces) DeleteSnapshot(id, snapshot string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	return g.DeleteSnapshot(snapshot)
}

// Duplicate creates a workspace with the data and the settings of another one,
// which can be running.
func (w *Workspaces) Duplicate(id, name string) (Workspace, error) {
	g, err := w.Guest(id)
	if err != nil {
		return Workspace{}, err
	}
	var s Workspace
	err = g.WithVolumes(func(volumes string) error {
		if s, err = w.Create(name); err != nil {
			return err
		}
		copied, err := w.Guest(s.ID)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(copied.Volumes()), 0o700)
		}
		if err == nil {
			err = guest.CloneVolumes(volumes, copied.Volumes())
		}
		if err == nil {
			s, err = w.copySettings(id, s.ID)
		}
		if err != nil {
			err = errors.Join(err, w.Delete(s.ID))
		}
		return err
	})
	if err != nil {
		return Workspace{}, err
	}
	return s, nil
}

func (w *Workspaces) copySettings(from, to string) (Workspace, error) {
	w.mu.Lock()
	i, j := w.index(from), w.index(to)
	if i < 0 || j < 0 {
		w.mu.Unlock()
		return Workspace{ID: to}, ErrNoWorkspace
	}
	s := w.list[i]
	s.ID, s.Name, s.Identity, s.SSHConfig, s.Shares = to, w.list[j].Name, false, false, nil
	s.Forwards = nil     // only one workspace can have a port
	s.Access = &Access{} // like any new workspace
	s.Net.Policy.Rules = slices.Clone(s.Net.Policy.Rules)
	s.Net.Names, s.Net.DNS = slices.Clone(s.Net.Names), slices.Clone(s.Net.DNS)
	w.list[j] = s
	err := w.save()
	w.mu.Unlock()
	if g, gerr := w.Guest(to); gerr == nil {
		g.SetNet(s.Net)
	}
	return s, err
}
