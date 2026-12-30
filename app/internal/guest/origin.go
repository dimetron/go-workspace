package guest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
)

// Linux programs carry no signature that could be checked. But the image came
// with the app, and no program of a workspace can change it on the Mac. So a
// file with the same hash as one in there is what the app was built with.

// imageFiles are the programs of an image.
type imageFiles struct {
	sums  map[string]string // by path
	paths map[string]string // by hash; one of them
}

// catalogue is an image that is read once.
type catalogue struct {
	key   string
	done  chan struct{}
	files *imageFiles
	err   error
}

var latest struct { // all workspaces have the same image
	sync.Mutex
	*catalogue
}

// filesOf returns the programs of an image, or nil while it is being read,
// which takes some seconds.
func filesOf(image string) (*imageFiles, error) {
	info, err := os.Stat(image)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprint(image, info.Size(), info.ModTime().UnixNano())
	latest.Lock()
	defer latest.Unlock()
	if latest.catalogue == nil || latest.key != key {
		c := &catalogue{key: key, done: make(chan struct{})}
		latest.catalogue = c
		go func() {
			c.files, c.err = readImage(image)
			close(c.done)
		}()
	}
	select {
	case <-latest.done:
		return latest.files, latest.err
	default:
		return nil, nil
	}
}

// compare sets the origin of a file of a program.
func (i *imageFiles) compare(app string, f *ProgramFile) {
	if f.SHA256 == "" {
		return
	}
	at, _, _ := strings.Cut(app, ":") // busybox:wget
	at = strings.TrimSuffix(at, "//deleted")
	own, inImage := i.sums[at]
	switch where, known := i.paths[f.SHA256]; {
	case own == f.SHA256:
		f.Origin = "image"
	case known:
		f.Origin, f.ImagePath = "renamed", where
	case inImage && !f.Container: // a container has files of its own at the same paths
		f.Origin = "changed"
	default:
		f.Origin = "other"
	}
}

type descriptor struct {
	Digest string `json:"digest"`
}

// readImage hashes the programs of an OCI archive.
func readImage(image string) (*imageFiles, error) {
	f, err := os.Open(image)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	blobs := map[string]*io.SectionReader{}
	for archive := tar.NewReader(f); ; {
		h, err := archive.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		at, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, err
		}
		blobs[path.Clean(h.Name)] = io.NewSectionReader(f, at, h.Size)
	}
	open := func(name string) (io.Reader, error) {
		if b := blobs[name]; b != nil {
			return b, nil
		}
		return nil, fmt.Errorf("the image has no %s", name)
	}
	load := func(name string, to any) error {
		b, err := open(name)
		if err != nil {
			return err
		}
		return json.NewDecoder(b).Decode(to)
	}
	blob := func(d descriptor) string { return "blobs/" + strings.Replace(d.Digest, ":", "/", 1) }

	var index struct{ Manifests []descriptor }
	if err := load("index.json", &index); err != nil {
		return nil, err
	}
	if len(index.Manifests) != 1 {
		return nil, errors.New("the image is not for one system")
	}
	var manifest struct{ Layers []descriptor }
	if err := load(blob(index.Manifests[0]), &manifest); err != nil {
		return nil, err
	}
	out := &imageFiles{sums: map[string]string{}, paths: map[string]string{}}
	for _, l := range manifest.Layers {
		b, err := open(blob(l))
		if err != nil {
			return nil, err
		}
		if err := out.addLayer(b); err != nil {
			return nil, err
		}
	}
	if len(out.sums) == 0 {
		return nil, errors.New("the image has no programs")
	}
	for at, sum := range out.sums {
		if old, ok := out.paths[sum]; !ok || at < old {
			out.paths[sum] = at
		}
	}
	return out, nil
}

func (i *imageFiles) addLayer(r io.Reader) error {
	first := make([]byte, 2)
	if _, err := io.ReadFull(r, first); err != nil {
		return err
	}
	r = io.MultiReader(bytes.NewReader(first), r)
	if first[0] == 0x1f && first[1] == 0x8b {
		z, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		r = z
	}
	for layer := tar.NewReader(r); ; {
		h, err := layer.Next()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		at := path.Clean("/" + h.Name)
		switch {
		case h.Typeflag == tar.TypeLink:
			if sum, ok := i.sums[path.Clean("/"+h.Linkname)]; ok {
				i.sums[at] = sum
			}
		case h.Typeflag == tar.TypeReg && h.Mode&0o111 != 0:
			sum := sha256.New()
			if _, err := io.Copy(sum, layer); err != nil {
				return err
			}
			i.sums[at] = hex.EncodeToString(sum.Sum(nil))
		}
	}
}
