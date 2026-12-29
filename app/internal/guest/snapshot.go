package guest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Snapshot is a copy of all data of a workspace: its volumes. The rest of the
// system is the same for all workspaces, and is new at each start.
//
// The copies are APFS clones. They are made in an instant and take no space
// until the workspace changes its data.
type Snapshot struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Live    bool      `json:"live"`             // taken while the workspace was running
	Size    int64     `json:"size"`             // what deleting it would free
	Update  bool      `json:"update,omitempty"` // taken by itself before an update
}

var snapshotID = regexp.MustCompile(`^\d{8}-\d{6}(-\d+)?$`)

const snapshotFile = "snapshot.json"

// Data is a path in the folder for what must not get lost.
func (g *Guest) Data(name string) string { return filepath.Join(cmp.Or(g.Home, g.Folder), name) }

func (g *Guest) Volumes() string { return g.Data("volumes") }

func (g *Guest) snapshot(id string) (string, error) {
	if !snapshotID.MatchString(id) {
		return "", errors.New("this is not the name of a snapshot")
	}
	dir := filepath.Join(g.Data("snapshots"), id)
	if _, err := os.Stat(filepath.Join(dir, snapshotFile)); err != nil {
		return "", errors.New("this snapshot does not exist")
	}
	return dir, nil
}

// Snapshots lists the snapshots, the newest first.
func (g *Guest) Snapshots() ([]Snapshot, error) {
	list := []Snapshot{}
	files, err := filepath.Glob(filepath.Join(g.Data("snapshots"), "*", snapshotFile))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		var s Snapshot
		if err != nil || json.Unmarshal(b, &s) != nil || s.ID != filepath.Base(filepath.Dir(f)) {
			continue
		}
		s.Size = ownSize(filepath.Join(filepath.Dir(f), "volumes"))
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b Snapshot) int { return cmp.Compare(b.ID, a.ID) })
	return list, nil
}

// flush makes a running guest write everything to its volumes. A paused one
// goes on for that moment. It is called with op held.
func (g *Guest) flush() (live bool, err error) {
	p := g.Current()
	if p == nil {
		return false, nil
	}
	if g.Status().State == "paused" {
		if err := g.lifecycle(p, "unpause"); err != nil {
			return true, err
		}
		defer func() { err = errors.Join(err, g.lifecycle(p, "pause")) }()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := g.Command(ctx, p, "sync").Run(); err != nil {
		return true, errors.New("the workspace could not write its data to the disk")
	}
	return true, nil
}

// TakeSnapshot copies the data. Of a running workspace the copy is as after a
// power failure: complete, but programs may have to recover from it.
func (g *Guest) TakeSnapshot(name string) (Snapshot, error) {
	g.op.Lock()
	defer g.op.Unlock()
	return g.takeSnapshot(name, false)
}

func (g *Guest) takeSnapshot(name string, update bool) (Snapshot, error) {
	name = strings.TrimSpace(name)
	if len(name) > 100 {
		return Snapshot{}, errors.New("enter a name of at most 100 characters")
	}
	live, err := g.flush()
	if err != nil {
		return Snapshot{}, err
	}
	if err := os.MkdirAll(g.Volumes(), 0o700); err != nil { // it has never been started
		return Snapshot{}, err
	}
	s := Snapshot{Name: name, Created: time.Now().Truncate(time.Second), Live: live, Update: update}
	root := g.Data("snapshots")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Snapshot{}, err
	}
	s.ID = s.Created.UTC().Format("20060102-150405")
	for n, base := 2, s.ID; ; n++ {
		if _, err := os.Lstat(filepath.Join(root, s.ID)); errors.Is(err, fs.ErrNotExist) {
			break
		}
		s.ID = fmt.Sprintf("%s-%d", base, n)
	}
	// Under another name until it is complete.
	dir, err := os.MkdirTemp(root, ".new-")
	if err != nil {
		return Snapshot{}, err
	}
	defer os.RemoveAll(dir)
	b, err := json.Marshal(s)
	if err == nil {
		err = CloneVolumes(g.Volumes(), filepath.Join(dir, "volumes"))
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, snapshotFile), b, 0o600)
	}
	if err == nil {
		err = os.Rename(dir, filepath.Join(root, s.ID))
	}
	return s, err
}

// beforeUpdate takes a snapshot before the first start with another system
// image, because its programs may convert the data. It replaces the one from
// the update before. g.op must be held.
func (g *Guest) beforeUpdate() error {
	digests, err := Layers(g.Image)
	if err != nil {
		return err
	}
	image := strings.Join(slices.Sorted(maps.Keys(digests)), "\n")
	mark := g.Data("system")
	if old, err := os.ReadFile(mark); err == nil && string(old) == image {
		return nil
	}
	if files, _ := filepath.Glob(filepath.Join(g.Volumes(), "*.ext4")); len(files) > 0 {
		before, err := g.Snapshots()
		if err != nil {
			return err
		}
		if _, err := g.takeSnapshot("Before the update", true); err != nil {
			return fmt.Errorf("the data could not be saved before the update: %w", err)
		}
		for _, s := range before {
			if s.Update {
				if dir, err := g.snapshot(s.ID); err == nil {
					os.RemoveAll(dir)
				}
			}
		}
	}
	return os.WriteFile(mark, []byte(image), 0o600)
}

// RestoreSnapshot stops the workspace and puts the data of a snapshot in
// place. What was there before becomes a snapshot of its own.
func (g *Guest) RestoreSnapshot(id string) error {
	g.op.Lock()
	defer g.op.Unlock()
	dir, err := g.snapshot(id)
	if err != nil {
		return err
	}
	g.stop()
	name := id
	if list, err := g.Snapshots(); err == nil {
		if i := slices.IndexFunc(list, func(s Snapshot) bool { return s.ID == id }); i >= 0 {
			name = cmp.Or(list[i].Name, id)
		}
	}
	if _, err := g.takeSnapshot(strings.ToValidUTF8(fmt.Sprintf("Before restoring %.60s", name), ""), false); err != nil {
		return fmt.Errorf("nothing was restored, because the present data could not be saved: %w", err)
	}
	fresh := g.Volumes() + ".new"
	if err := os.RemoveAll(fresh); err != nil {
		return err
	}
	if err := CloneVolumes(filepath.Join(dir, "volumes"), fresh); err != nil {
		return errors.Join(err, os.RemoveAll(fresh))
	}
	// Both change places in one step, so there is no moment without data.
	if err := exchange(fresh, g.Volumes()); err != nil {
		return errors.Join(err, os.RemoveAll(fresh))
	}
	return os.RemoveAll(fresh)
}

// DeleteSnapshot deletes a snapshot.
func (g *Guest) DeleteSnapshot(id string) error {
	g.op.Lock()
	defer g.op.Unlock()
	dir, err := g.snapshot(id)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// WithVolumes calls f with the folder of the volumes. Everything that programs
// have written is in there, and the guest neither starts nor stops meanwhile.
func (g *Guest) WithVolumes(f func(folder string) error) error {
	g.op.Lock()
	defer g.op.Unlock()
	if _, err := g.flush(); err != nil {
		return err
	}
	if err := os.MkdirAll(g.Volumes(), 0o700); err != nil {
		return err
	}
	return f(g.Volumes())
}

// CloneVolumes copies the volumes in from to the new folder to.
func CloneVolumes(from, to string) error {
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(from, "*.ext4"))
	if err != nil {
		return err
	}
	for _, f := range files {
		copied := filepath.Join(to, filepath.Base(f))
		if err := cloneFile(f, copied); err != nil {
			return &fs.PathError{Op: "clone", Path: f, Err: err}
		}
	}
	return nil
}
