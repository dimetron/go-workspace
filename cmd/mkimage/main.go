// mkimage assembles the guest Linux image as one OCI archive. It works offline
// from files that the Taskfile has downloaded and verified, and its output is
// reproducible: the same inputs give the same bytes.
//
//	mkimage -o image.tar -base alpine-minirootfs.tar.gz SRC:/guest/path[:mode]...
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strconv"
	"strings"
)

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int               `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("mkimage: ")
	out := flag.String("o", "image.tar", "output archive")
	base := flag.String("base", "", "gzipped root filesystem tarball")
	name := flag.String("name", "go-workspace/linux:latest", "image reference")
	arch := flag.String("arch", "arm64", "guest architecture")
	flag.Parse()
	if err := build(*out, *base, *name, *arch, flag.Args()); err != nil {
		log.Fatal(err)
	}
}

func build(out, base, name, arch string, files []string) error {
	baseGz, err := os.ReadFile(base)
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(bytes.NewReader(baseGz))
	if err != nil {
		return fmt.Errorf("%s: %w", base, err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, zr); err != nil {
		return fmt.Errorf("%s: %w", base, err)
	}
	overlay, err := layer(files)
	if err != nil {
		return err
	}

	blobs := map[string][]byte{}
	var order []string
	add := func(mediaType string, b []byte) descriptor {
		sum := fmt.Sprintf("%x", sha256.Sum256(b))
		if _, ok := blobs[sum]; !ok {
			order = append(order, sum)
		}
		blobs[sum] = b
		return descriptor{MediaType: mediaType, Digest: "sha256:" + sum, Size: len(b)}
	}
	const v1 = "application/vnd.oci.image."
	layers := []descriptor{
		add(v1+"layer.v1.tar+gzip", baseGz),
		add(v1+"layer.v1.tar", overlay),
	}
	config, err := json.Marshal(map[string]any{
		"architecture": arch,
		"os":           "linux",
		"config": map[string]any{
			"Env": []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"},
			"Cmd": []string{"/bin/sh"},
		},
		"rootfs": map[string]any{
			"type":     "layers",
			"diff_ids": []string{fmt.Sprintf("sha256:%x", h.Sum(nil)), layers[1].Digest},
		},
	})
	if err != nil {
		return err
	}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     v1 + "manifest.v1+json",
		"config":        add(v1+"config.v1+json", config),
		"layers":        layers,
	})
	if err != nil {
		return err
	}
	md := add(v1+"manifest.v1+json", manifest)
	md.Annotations = map[string]string{
		"org.opencontainers.image.ref.name": name,
		"io.containerd.image.name":          "docker.io/" + name, // the name docker load uses
	}
	index, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     v1 + "index.v1+json",
		"manifests":     []descriptor{md},
	})
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	put := func(name string, b []byte) {
		if err == nil {
			err = writeFile(tw, name, 0o644, b)
		}
	}
	put("oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`))
	put("index.json", index)
	for _, sum := range order {
		put("blobs/sha256/"+sum, blobs[sum])
	}
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	// Rename into place so that a running guest never sees half an image.
	if err := os.WriteFile(out+".tmp", buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(out+".tmp", out)
}

// layer builds the overlay tar from SRC:/guest/path[:octal mode] specs.
func layer(files []string) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	seen := map[string]bool{"/": true, "/usr": true, "/lib": true, "/etc": true, "/usr/local": true}
	for _, spec := range files {
		p := strings.Split(spec, ":")
		if len(p) < 2 || !path.IsAbs(p[1]) {
			return nil, fmt.Errorf("bad file spec %q", spec)
		}
		mode := int64(0o644)
		if len(p) > 2 {
			m, err := strconv.ParseInt(p[2], 8, 32)
			if err != nil {
				return nil, fmt.Errorf("bad mode in %q", spec)
			}
			mode = m
		}
		b, err := os.ReadFile(p[0])
		if err != nil {
			return nil, err
		}
		var parents []string
		for d := path.Dir(p[1]); !seen[d]; d = path.Dir(d) {
			seen[d] = true
			parents = append(parents, d)
		}
		for i := len(parents) - 1; i >= 0; i-- {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: parents[i][1:] + "/", Mode: 0o755}); err != nil {
				return nil, err
			}
		}
		if err := writeFile(tw, p[1][1:], mode, b); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), tw.Close()
}

func writeFile(tw *tar.Writer, name string, mode int64, b []byte) error {
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: int64(len(b))}); err != nil {
		return err
	}
	_, err := tw.Write(b)
	return err
}
