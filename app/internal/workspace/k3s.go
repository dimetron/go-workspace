package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"go-workspace/app/internal/guest"
)

// K3sVersion is a release of k3s that can be chosen.
type K3sVersion struct {
	Version  string   `json:"version"`
	Channels []string `json:"channels"` // stable, latest
	// Reset says why the cluster cannot be kept with this version. It is empty
	// if it can.
	Reset string `json:"reset,omitempty"`
}

// K3sVersions is the list to choose from.
type K3sVersions struct {
	Installed string       `json:"installed"` // empty if k3s is not
	Versions  []K3sVersion `json:"versions"`  // the newest first, always with the installed one
	Problem   string       `json:"problem,omitempty"`
}

const (
	k3sChannels    = "https://update.k3s.io/v1-release/channels"
	channelsMaxAge = 24 * time.Hour
	recentMinors   = 5
)

// k3sRelease must match before a version reaches a command line or an address.
var k3sRelease = regexp.MustCompile(`^v([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\+k3s([0-9]{1,3})$`)

// release is a version as numbers: major, minor, patch, and the one of k3s.
type release [4]int

func parseRelease(s string) (r release, err error) {
	m := k3sRelease.FindStringSubmatch(s)
	if m == nil {
		return r, errors.New("a k3s version looks like v1.37.4+k3s1")
	}
	for i := range r {
		r[i], _ = strconv.Atoi(m[i+1])
	}
	return r, nil
}

// resetReason says why a cluster of version from cannot go on with to.
func resetReason(from, to string) (string, error) {
	target, err := parseRelease(to)
	if err != nil || from == "" {
		return "", err
	}
	current, err := parseRelease(from)
	switch {
	case err != nil:
		return "The installed version is not known until k3s has run once", nil
	case slices.Compare(target[:], current[:]) < 0:
		return "Kubernetes cannot go back to an older version", nil
	case target[0] != current[0] || target[1] > current[1]+1:
		return fmt.Sprintf("Kubernetes upgrades one minor version at a time, so v%d.%d comes first", current[0], current[1]+1), nil
	}
	return "", nil
}

type k3sChannel struct{ Name, Latest string }

// channelCache keeps the list of releases for all workspaces.
type channelCache struct {
	mu  sync.Mutex
	url string // for tests
}

// get returns the release channels: from file if that is recent, else from the
// internet, and if that fails from file again, with the reason.
func (c *channelCache) get(ctx context.Context, file string) ([]k3sChannel, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	read := func(b []byte) (l []k3sChannel, err error) {
		var answer struct{ Data []k3sChannel }
		if err := json.Unmarshal(b, &answer); err != nil {
			return nil, err
		}
		for _, d := range answer.Data { // some channels are empty or test releases
			if _, err := parseRelease(d.Latest); err == nil {
				l = append(l, d)
			}
		}
		if len(l) == 0 {
			err = errors.New("no releases")
		}
		return l, err
	}
	var saved []k3sChannel
	if b, err := os.ReadFile(file); err == nil {
		saved, _ = read(b)
	}
	if s, err := os.Stat(file); err == nil && saved != nil && time.Since(s.ModTime()) < channelsMaxAge {
		return saved, nil
	}
	b, err := fetch(ctx, cmp.Or(c.url, k3sChannels))
	if err == nil {
		var l []k3sChannel
		if l, err = read(b); err == nil {
			os.MkdirAll(filepath.Dir(file), 0o700)
			os.WriteFile(file, b, 0o600)
			return l, nil
		}
	}
	return saved, errors.New("the list of k3s versions cannot be loaded now")
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return nil, errors.New(r.Status)
	}
	return io.ReadAll(io.LimitReader(r.Body, 1<<20))
}

// chooseVersions picks from the channels: stable, latest, the last few minor
// versions, and those that an installed cluster can go to.
func chooseVersions(channels []k3sChannel, installed string) []K3sVersion {
	byVersion := map[string]*K3sVersion{}
	add := func(version, channel string) {
		v := byVersion[version]
		if v == nil {
			reason, err := resetReason(installed, version)
			if err != nil {
				return
			}
			v = &K3sVersion{Version: version, Channels: []string{}, Reset: reason}
			byVersion[version] = v
		}
		if channel != "" {
			v.Channels = append(v.Channels, channel)
		}
	}
	current, unknown := parseRelease(installed)
	if unknown == nil {
		add(installed, "")
	}
	newest := 0
	for _, c := range channels {
		if c.Name == "latest" {
			r, _ := parseRelease(c.Latest)
			newest = r[1]
		}
	}
	for _, c := range channels {
		r, _ := parseRelease(c.Latest)
		switch {
		case c.Name == "stable" || c.Name == "latest":
			add(c.Latest, c.Name)
		case c.Name != fmt.Sprintf("v%d.%d", r[0], r[1]):
		case r[1] > newest-recentMinors, unknown == nil && (r[1] == current[1] || r[1] == current[1]+1):
			add(c.Latest, "")
		}
	}
	l := []K3sVersion{}
	for _, v := range byVersion {
		l = append(l, *v)
	}
	slices.SortFunc(l, func(a, b K3sVersion) int {
		x, _ := parseRelease(a.Version)
		y, _ := parseRelease(b.Version)
		return slices.Compare(y[:], x[:])
	})
	return l
}

// K3sVersions lists the versions of k3s that a workspace can run.
func (w *Workspaces) K3sVersions(ctx context.Context, id string) (K3sVersions, error) {
	g, err := w.Guest(id)
	if err != nil {
		return K3sVersions{}, err
	}
	a, err := g.AddOns(ctx)
	if err != nil {
		return K3sVersions{}, err
	}
	installed := a.State("k3s").Version
	channels, err := w.channels.get(ctx, filepath.Join(w.Cache, "k3s-channels.json"))
	v := K3sVersions{Installed: installed, Versions: chooseVersions(channels, installed)}
	if err != nil {
		v.Problem = err.Error()
	}
	return v, nil
}

// SetK3sVersion installs version, or changes to it, and starts it. If the
// cluster cannot be kept, it needs reset, the user's consent to delete it.
func (w *Workspaces) SetK3sVersion(ctx context.Context, id, version string, reset bool) error {
	if _, err := parseRelease(version); err != nil {
		return err
	}
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	a, err := g.AddOns(ctx)
	if err != nil {
		return err
	}
	g.SetJob("k3s", guest.Job{})
	action := "start"
	if k := a.State("k3s"); k.State != "absent" {
		reason, err := resetReason(cmp.Or(k.Version, "unknown"), version)
		if err != nil {
			return err
		}
		if reason != "" && !reset {
			return errors.New(reason + ". Only a fresh cluster can use " + version + ", and that deletes this one with all its data")
		}
		if reason != "" {
			action = "reset"
		}
	}
	return w.addOn(ctx, g, id, "k3s", action, version)
}
