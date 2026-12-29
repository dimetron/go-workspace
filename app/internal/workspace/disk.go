package workspace

import (
	"cmp"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go-workspace/app/internal/guest"
)

// Disk is what the app keeps on the disk of the Mac.
type Disk struct {
	Total int64       `json:"total"` // of the Mac's disk
	Free  int64       `json:"free"`
	All   guest.Block `json:"all"`
}

// Disk measures everything that the app stores. Inside a volume it can only
// look while its workspace is running.
func (w *Workspaces) Disk(ctx context.Context) (Disk, error) {
	total, free, err := diskSpace(w.Cache)
	if err != nil {
		return Disk{}, err
	}
	d := Disk{Total: total, Free: free, All: guest.Block{Name: "go-workspace"}}
	space, err := w.SnapshotSpace()
	if err != nil {
		log.Print("snapshots: ", err) // then what they share is missing below
	}
	for _, s := range w.List() {
		g, err := w.Guest(s.ID)
		if err != nil {
			continue // deleted in the meantime
		}
		b := g.Disk(ctx)
		b.Name = s.Name
		addShared(&b, s.ID, space)
		b.BelongsTo(s.ID)
		d.All.Parts = append(d.All.Parts, b)
	}
	system, err := w.systemImages()
	if err != nil {
		return Disk{}, err
	}
	d.All.Parts = append(d.All.Parts, system)
	d.All.Sum()
	return d, nil
}

// addShared adds what only several snapshots of a workspace have together.
func addShared(b *guest.Block, id string, space SnapshotSpace) {
	i := slices.IndexFunc(space.Each, func(e SnapshotsSpace) bool { return e.Workspace == id })
	if i < 0 {
		return
	}
	at := slices.IndexFunc(b.Parts, func(p guest.Block) bool { return p.Kind == "snapshots" })
	if at < 0 {
		b.Parts = append(b.Parts, guest.Block{Name: "Snapshots", Kind: "snapshots"})
		at = len(b.Parts) - 1
	}
	all := &b.Parts[at]
	all.Parts = append(all.Parts, guest.Block{Name: "Shared by snapshots", Kind: "snapshots", Size: space.Each[i].Size - all.Size,
		Note: "Free again when all snapshots that share it are deleted."})
	all.Sum()
	b.Sum()
}

// systemImages measures the unpacked guest images. Those of older versions of
// the app are of no use any more.
func (w *Workspaces) systemImages() (guest.Block, error) {
	b := guest.Block{Name: "Linux system", Kind: "system", Note: "Shared by all workspaces, which cannot change it."}
	used, err := guest.Layers(w.Image)
	if err != nil {
		return b, err
	}
	present, old := guest.Block{Name: "In use", Kind: "system"}, guest.Block{Name: "Older versions", Kind: "system", Note: "Left behind by updates of this app.", Clean: "old-systems"}
	files, err := os.ReadDir(w.Cache)
	for _, f := range files {
		if m := guest.LayerFile.FindStringSubmatch(f.Name()); m != nil {
			if size := guest.Allocated(filepath.Join(w.Cache, f.Name())); used[m[1]] {
				present.Size += size
			} else {
				old.Size += size
			}
		}
	}
	b.Parts = []guest.Block{present, old}
	b.Sum()
	return b, err
}

// CleanUp frees space. what is the Clean of a Block.
func (w *Workspaces) CleanUp(ctx context.Context, id, what string) error {
	if what == "old-systems" {
		return w.removeOldSystems()
	}
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	if snapshot, ok := strings.CutPrefix(what, "snapshot:"); ok {
		return g.DeleteSnapshot(snapshot)
	}
	if what != "build-cache" {
		return errors.New("unknown clean-up")
	}
	p := g.Current()
	if p == nil {
		return errors.New("start the workspace first")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	stderr := &guest.Tail{Max: 4096}
	// Never images or volumes: Docker does not know which ones k3s uses.
	cmd := g.Command(ctx, p, "sh", "-c", "docker builder prune -af >/dev/null && sync")
	cmd.Stderr = stderr
	if cmd.Run() != nil {
		return errors.New(cmp.Or(guest.Explain(stderr.String()), "Docker did not delete its build cache"))
	}
	return nil
}

func (w *Workspaces) removeOldSystems() error {
	used, err := guest.Layers(w.Image)
	if err != nil {
		return err
	}
	files, err := os.ReadDir(w.Cache)
	for _, f := range files {
		if m := guest.LayerFile.FindStringSubmatch(f.Name()); m != nil && !used[m[1]] {
			err = errors.Join(err, os.Remove(filepath.Join(w.Cache, f.Name())))
		}
	}
	return err
}
