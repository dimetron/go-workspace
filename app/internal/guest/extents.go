package guest

import (
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Extents are places on the disk of the Mac, in bytes. Files that are clones of
// each other have the same places for what they share. That is the only way to
// tell what several snapshots take together: APFS says what a file has for
// itself, but data that two snapshots share only with each other counts for
// neither.
type Extents []extent

type extent struct{ from, to int64 }

// VolumeExtents returns where the volumes in a folder are.
func VolumeExtents(folder string) (Extents, error) {
	files, err := filepath.Glob(filepath.Join(folder, "*.ext4"))
	if err != nil {
		return nil, err
	}
	var all Extents
	for _, name := range files {
		e, err := fileExtents(name)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted in the meantime
		}
		if err != nil {
			return nil, err
		}
		all = append(all, e...)
	}
	return all, nil
}

// SnapshotExtents returns where the data of a snapshot is.
func (g *Guest) SnapshotExtents(id string) (Extents, error) {
	dir, err := g.snapshot(id)
	if err != nil {
		return nil, err
	}
	return VolumeExtents(filepath.Join(dir, "volumes"))
}

func fileExtents(name string) (Extents, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var list Extents
	for at := int64(0); ; {
		from, to, err := nextData(f, at)
		if err == io.EOF {
			return list, nil // only a hole is left
		}
		if err != nil {
			return nil, &os.PathError{Op: "seek", Path: name, Err: err}
		}
		for from < to {
			place, size := onDisk(f, from, to-from)
			if size <= 0 { // not written to the disk yet
				from += 1 << 20
				continue
			}
			if n := len(list); n > 0 && list[n-1].to == place {
				list[n-1].to += size
			} else {
				list = append(list, extent{place, place + size})
			}
			from += size
		}
		at = to
	}
}

// Union returns the places of all, each only once.
func Union(all ...Extents) Extents {
	list := slices.Concat(all...)
	slices.SortFunc(list, func(a, b extent) int { return cmp.Compare(a.from, b.from) })
	merged := list[:0]
	for _, e := range list {
		if n := len(merged); n > 0 && e.from <= merged[n-1].to {
			merged[n-1].to = max(merged[n-1].to, e.to)
		} else {
			merged = append(merged, e)
		}
	}
	return merged
}

// Outside returns how many bytes of e are not in other. Both must come from
// Union.
func (e Extents) Outside(other Extents) (size int64) {
	i := 0
	for _, x := range e {
		size += x.to - x.from
		for i < len(other) && other[i].to <= x.from {
			i++
		}
		for j := i; j < len(other) && other[j].from < x.to; j++ {
			size -= min(x.to, other[j].to) - max(x.from, other[j].from)
		}
	}
	return size
}
