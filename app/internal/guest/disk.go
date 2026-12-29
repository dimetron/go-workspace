package guest

import (
	"archive/tar"
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Block is a part of the disk use, made of smaller ones.
type Block struct {
	Name string `json:"name"`
	// Kind is projects, home, docker, k3s, registry, packages, snapshots, system or
	// workspace.
	Kind  string `json:"kind"`
	Size  int64  `json:"size"` // bytes on the disk of the Mac
	Note  string `json:"note,omitempty"`
	Clean string `json:"clean,omitempty"` // what CleanUp can do about it
	// Workspace is the ID of the workspace that it belongs to.
	Workspace string  `json:"workspace,omitempty"`
	Parts     []Block `json:"parts,omitempty"`
}

// volumeKinds describes the volumes by the end of their name.
var volumeKinds = map[string]struct{ name, kind, note string }{
	"projects": {"Projects", "projects", "Your clones and worktrees."},
	"home":     {"Home folder", "home", "/root: settings, logins and history of your programs."},
	"docker":   {"Docker", "docker", "Images, containers and volumes."},
	"k3s":      {"k3s", "k3s", "The cluster, its images and volumes."},
	"registry": {"Image registry", "registry", "Images that were pushed to localhost:5000."},
	"packages": {"Packages", "packages", "Downloaded programs, so that Docker and k3s start without a download."},
}

// partNames describes folders in the volumes. A folder that is not listed
// counts for the nearest one above it that is.
var partNames = map[string]struct{ name, note, clean string }{
	"/var/lib/docker/containerd":            {"Images and containers", "The layers of images, and what containers have changed. The build cache is in here too.", ""},
	"/var/lib/docker/volumes":               {"Volumes", "Data that containers keep. Docker never deletes it by itself.", ""},
	"/var/lib/docker/containers":            {"Logs", "What containers have printed.", ""},
	"/var/lib/docker/registry":              {"Image registry", "Images that were pushed to localhost:5000.", ""},
	"/var/lib/rancher/k3s/agent/containerd": {"Images and pods", "The layers of images, and what pods have changed.", ""},
	"/var/lib/rancher/k3s/storage":          {"Persistent volumes", "Data that pods keep.", ""},
	"/var/lib/rancher/k3s/server":           {"Cluster", "The database and the certificates of the cluster.", ""},
}

func (b *Block) BelongsTo(workspace string) {
	b.Workspace = workspace
	for i := range b.Parts {
		b.Parts[i].BelongsTo(workspace)
	}
}

// Sum sorts the parts by size and adds them up.
func (b *Block) Sum() {
	b.Parts = slices.DeleteFunc(b.Parts, func(p Block) bool { return p.Size <= 0 })
	slices.SortStableFunc(b.Parts, func(x, y Block) int { return cmp.Compare(y.Size, x.Size) })
	b.Size = 0
	for _, p := range b.Parts {
		b.Size += p.Size
	}
}

// Disk measures the volumes and snapshots of a workspace.
func (g *Guest) Disk(ctx context.Context) Block {
	all := Block{Kind: "workspace"}
	inside := g.folders(ctx)
	files, _ := filepath.Glob(filepath.Join(g.Volumes(), "*.ext4"))
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".ext4")
		about, ok := volumeKinds[name[strings.LastIndex(name, "-")+1:]]
		if !ok {
			about.name, about.kind = name, "other"
		}
		b := Block{Name: about.name, Kind: about.kind, Note: about.note, Size: Allocated(f)}
		for _, v := range volumes {
			if volume, at, _ := strings.Cut(v, ":"); volume == name {
				b.Parts = parts(b, at, inside)
				for i := range b.Parts {
					if at == "/var/lib/docker" && b.Parts[i].Name == partNames["/var/lib/docker/containerd"].name {
						b.Parts[i].Parts = imageParts(b.Parts[i], g.dockerUsage(ctx))
					}
				}
			}
		}
		all.Parts = append(all.Parts, b)
	}
	if list, err := g.Snapshots(); err == nil && len(list) > 0 {
		s := Block{Name: "Snapshots", Kind: "snapshots", Note: "Only data that has changed since takes space."}
		for _, one := range list {
			s.Parts = append(s.Parts, Block{Name: cmp.Or(one.Name, one.Created.Format("2 Jan 15:04")), Kind: "snapshots", Size: one.Size, Clean: "snapshot:" + one.ID})
		}
		s.Sum()
		all.Parts = append(all.Parts, s)
	}
	all.Sum()
	return all
}

// parts divides a volume that is mounted at a folder. sizes has the total size
// of each folder in it.
func parts(volume Block, at string, sizes map[string]int64) []Block {
	total, ok := sizes[at]
	if !ok {
		return nil
	}
	var list []Block
	rest := total
	add := func(name, note, clean string, size int64) {
		list = append(list, Block{Name: name, Kind: volume.Kind, Note: note, Clean: clean, Size: size})
		rest -= size
	}
	for folder, size := range sizes {
		if about, ok := partNames[folder]; ok && strings.HasPrefix(folder, at+"/") {
			add(about.name, about.note, about.clean, size)
		} else if at == ProjectsInGuest && path.Dir(folder) == at && path.Base(folder) != "lost+found" {
			add(path.Base(folder), "", "", size)
		}
	}
	if len(list) == 0 {
		return nil
	}
	if rest > 0 {
		add("Other", "", "", rest)
	}
	if spare := volume.Size - total; spare > 0 {
		add("File system", "Its index, journal and spare space.", "", spare)
	}
	b := Block{Parts: list}
	b.Sum()
	return b.Parts
}

// usage is what `docker system df` knows.
type usage struct {
	Images     []struct{ ID, Repository, Tag, UniqueSize string }
	BuildCache []struct{ Shared, Size string }
}

// dockerUsage is empty unless Docker is running.
func (g *Guest) dockerUsage(ctx context.Context) (u usage) {
	p := g.Current()
	if p == nil {
		return u
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if out, err := g.Command(ctx, p, "docker", "system", "df", "-v", "--format", "{{json .}}").Output(); err == nil {
		json.Unmarshal(out, &u)
	}
	return u
}

// imageParts divides the folder of containerd: into the build cache, what each
// image has for itself, and the rest.
func imageParts(folder Block, u usage) []Block {
	cache := Block{Name: "Build cache", Kind: folder.Kind, Clean: "build-cache", Note: "What docker build keeps to be faster the next time. No image needs it."}
	for _, c := range u.BuildCache {
		if c.Shared != "true" {
			cache.Size += dockerSize(c.Size)
		}
	}
	list, seen := []Block{cache}, map[string]bool{}
	for _, i := range u.Images {
		if seen[i.ID] {
			continue // the same image under another name
		}
		seen[i.ID] = true
		name := i.Repository + ":" + i.Tag
		if i.Repository == "<none>" {
			name = strings.TrimPrefix(i.ID, "sha256:")[:min(12, len(strings.TrimPrefix(i.ID, "sha256:")))]
		}
		list = append(list, Block{Name: name, Kind: folder.Kind, Size: dockerSize(i.UniqueSize),
			Note: "What no other image shares. Pods of k3s may need this image, although Docker calls it unused."})
	}
	b := Block{Parts: list}
	b.Sum()
	if b.Size == 0 || b.Size > folder.Size {
		return nil // Docker is not running, or has changed since
	}
	b.Parts = append(b.Parts, Block{Name: "Shared layers and containers", Kind: folder.Kind, Size: folder.Size - b.Size})
	b.Sum()
	return b.Parts
}

// dockerSize reads a size as Docker prints it, such as 9.98GB.
func dockerSize(s string) int64 {
	number := strings.TrimRight(s, "BkMGT")
	n, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0
	}
	return int64(n * map[string]float64{"kB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12, "B": 1}[s[len(number):]])
}

// folders returns the size of the folders in the volumes of a running guest.
func (g *Guest) folders(ctx context.Context) map[string]int64 {
	sizes := map[string]int64{}
	p := g.Current()
	if p == nil {
		return sizes
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args := []string{"du", "-xk", "-d", "3"}
	for _, v := range volumes {
		_, at, _ := strings.Cut(v, ":")
		args = append(args, at)
	}
	out, _ := g.Command(ctx, p, args...).Output() // files may vanish while it looks
	for lines := bufio.NewScanner(strings.NewReader(string(out))); lines.Scan(); {
		size, folder, _ := strings.Cut(lines.Text(), "\t")
		if n, err := strconv.ParseInt(size, 10, 64); err == nil {
			sizes[folder] = n << 10
		}
	}
	return sizes
}

// ownSize returns the space that only the files in a folder take, and that
// deleting them would free: clones share the rest with other files.
func ownSize(dir string) (size int64) {
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		size += private(f)
	}
	return size
}

var LayerFile = regexp.MustCompile(`^([0-9a-f]{64})\.[a-z0-9.-]+$`)

// Layers returns the digests of the layers of an OCI image in a tar file.
func Layers(image string) (map[string]bool, error) {
	f, err := os.Open(image)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	digests := map[string]bool{}
	for t := tar.NewReader(f); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Size > 1<<20 {
			continue // a layer
		}
		var manifest struct{ Layers []struct{ Digest string } }
		if json.NewDecoder(t).Decode(&manifest) == nil {
			for _, l := range manifest.Layers {
				digests[strings.TrimPrefix(l.Digest, "sha256:")] = true
			}
		}
	}
	if len(digests) == 0 {
		return nil, errors.New("the Linux image has no layers")
	}
	return digests, nil
}
