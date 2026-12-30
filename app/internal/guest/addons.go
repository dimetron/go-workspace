// Package guest runs one Linux guest: its process, terminals, networks, add-ons,
// shared folders and snapshots. It knows nothing about the other guests.
package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Docker, k3s and an image registry are not part of the image. The guest's
// addon command installs them on demand; their data and packages live in
// volumes.

// AddOnNames is in the order in which they start: the others can need images
// from the registry, and k3s those of Docker.
var AddOnNames = []string{"registry", "docker", "k3s"}

// imageTag matches NAME:TAG.
var imageTag = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,254}:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

const addonTimeout = 10 * time.Minute // the first start downloads the packages

// volumes outlive the guest.
var volumes = []string{
	volumePrefix + "docker:/var/lib/docker",
	volumePrefix + "k3s:/var/lib/rancher",
	volumePrefix + "registry:/var/lib/registry",
	volumePrefix + "packages:/etc/apk/cache",
	projectsVolume,
	volumePrefix + "home:/root",
}

const (
	volumePrefix    = "go-workspace-"
	oldVolumePrefix = "go-wifi-" // the first name of the app
)

// renameVolumes gives the volumes in a folder the names of today. A snapshot can
// bring back the old ones. The guest must not run. What has a volume with the
// new name already stays as it is: both can have data.
func renameVolumes(folder string) error {
	old, err := filepath.Glob(filepath.Join(folder, oldVolumePrefix+"*.ext4"))
	if err != nil {
		return err
	}
	for _, f := range old {
		to := filepath.Join(folder, volumePrefix+strings.TrimPrefix(filepath.Base(f), oldVolumePrefix))
		if _, err := os.Lstat(to); err == nil {
			log.Printf("volumes: %s is not used, because %s is there too", f, filepath.Base(to))
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Rename(f, to); err != nil {
			return err
		}
	}
	return nil
}

// AddOns is the answer of `addon status`, with how to use both from the Mac.
type AddOns struct {
	Docker    json.RawMessage `json:"docker"`
	K3s       json.RawMessage `json:"k3s"`
	Registry  json.RawMessage `json:"registry,omitempty"`
	Tailscale json.RawMessage `json:"tailscale,omitempty"`
	// Access says which Services the user allows.
	Access map[string]bool `json:"access"`
	// DockerHost and Kubeconfig are values for the variables DOCKER_HOST and
	// KUBECONFIG in a terminal on the Mac.
	DockerHost string `json:"dockerHost"`
	Kubeconfig string `json:"kubeconfig"`
	// Jobs has the add-ons that the app started by itself.
	Jobs map[string]Job `json:"jobs"`
}

// Job is an add-on that starts with the workspace.
type Job struct {
	Busy   bool   `json:"busy"`
	Failed string `json:"failed,omitempty"`
}

type jobs struct {
	mu sync.Mutex
	m  map[string]Job
}

func (j *jobs) set(name string, s Job) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.m == nil {
		j.m = map[string]Job{}
	}
	j.m[name] = s
}

func (j *jobs) get() map[string]Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return maps.Clone(j.m)
}

// SetJob notes what the app does with an add-on by itself.
func (g *Guest) SetJob(name string, s Job) { g.jobs.set(name, s) }

type AddOnState struct{ State, Version string }

// State returns the parts that all add-ons have in common.
func (a AddOns) State(name string) AddOnState {
	var s struct {
		AddOnState
		Nodes []struct{ Version string }
	}
	raw := map[string]json.RawMessage{"docker": a.Docker, "k3s": a.K3s, "registry": a.Registry}[name]
	json.Unmarshal(raw, &s) // an unknown state is empty
	if s.Version == "" && len(s.Nodes) > 0 {
		s.Version = s.Nodes[0].Version
	}
	// Alpine calls its build of v1.36.2+k3s1 v1.36.2-k3s1.
	s.Version = strings.Replace(s.Version, "-k3s", "+k3s", 1)
	return s.AddOnState
}

func (g *Guest) DockerSocket() string { return filepath.Join(g.Folder, "docker.sock") }

func (g *Guest) Kubeconfig() string { return filepath.Join(g.Folder, "kubeconfig.yaml") }

// addonArgs returns the options that make add-ons persistent and reachable
// from the Mac.
func (g *Guest) addonArgs(p *Process, networked bool) []string {
	var args []string
	for _, v := range volumes {
		args = append(args, "-v", v)
	}
	args = append(args, "-p", "unix:"+p.dockerSocket()+":unix:/var/run/docker.sock")
	if networked {
		args = append(args, "--auto-publish", "--auto-publish-addr", PublishAddr, "-p", "unix:"+p.kubeSocket()+":6443")
		for _, port := range k3sPorts {
			args = append(args, "-p", fmt.Sprintf("unix:%s:%d", filepath.Join(p.dir, fmt.Sprint(port)), port))
		}
	}
	return args
}

// AddOns reports the state of all add-ons.
func (g *Guest) AddOns(ctx context.Context) (AddOns, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := g.Addon(ctx, "status")
	if err != nil {
		return AddOns{}, err
	}
	a := AddOns{DockerHost: "unix://" + g.DockerSocket(), Kubeconfig: g.Kubeconfig()}
	if err := json.Unmarshal(out, &a); err != nil {
		return AddOns{}, errors.New("the add-on command returned no usable answer")
	}
	a.Jobs, a.Access = g.jobs.get(), map[string]bool{}
	for _, s := range Services {
		a.Access[s] = g.Allows(s)
	}
	if s := a.State("k3s").State; s == "stopped" || s == "absent" {
		g.forwards.stopAll() // somebody stopped it in a terminal
	}
	return a, nil
}

// AddOn starts, stops or removes an add-on. Start installs it first if
// needed. Remove deletes all its data.
func (g *Guest) AddOn(ctx context.Context, name, action string) error {
	if !slices.Contains(AddOnNames, name) || !slices.Contains([]string{"start", "stop", "remove"}, action) {
		return errors.New("unknown add-on or action")
	}
	return g.RunAddOn(ctx, name, action)
}

// RunAddOn runs an action. For k3s, a version may follow it.
func (g *Guest) RunAddOn(ctx context.Context, name, action string, version ...string) error {
	g.addonOp.Lock()
	defer g.addonOp.Unlock()
	ctx, cancel := context.WithTimeout(ctx, addonTimeout)
	defer cancel()
	if name == "k3s" && action != "start" {
		g.forwards.stopAll()
	}
	if _, err := g.Addon(ctx, append([]string{name, action}, version...)...); err != nil {
		return err
	}
	if name == "k3s" && (action == "start" || action == "reset") {
		return g.SaveKubeconfig(ctx)
	}
	return nil
}

// DeleteImage deletes NAME:TAG from the registry.
func (g *Guest) DeleteImage(ctx context.Context, image string) error {
	if !imageTag.MatchString(image) {
		return errors.New("this is not an image in the registry")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := g.Addon(ctx, "registry", "delete", image)
	return err
}

// Container starts, stops or removes one Docker container.
func (g *Guest) Container(ctx context.Context, action, name string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if p := g.Current(); action == "start" && p != nil && g.Need != nil {
		d := newDockerDoor(p.dockerSocket(), g.Need)
		defer d.close()
		if sources, project := d.inspect(ctx, url.PathEscape(name)).sources(); len(sources) > 0 {
			if err := g.Need(ctx, sources, project); err != nil {
				return err
			}
		}
	}
	_, err := g.Addon(ctx, "docker", "container", action, name)
	return err
}

// SaveKubeconfig writes the cluster's administrator access for kubectl on
// the Mac, readable by the user only, if the Mac may use it.
func (g *Guest) SaveKubeconfig(ctx context.Context) error {
	if !g.Allows("k3s") {
		return nil
	}
	p := g.Current()
	if p == nil {
		return errors.New("the guest is not running")
	}
	out, err := g.Command(ctx, p, "cat", "/etc/rancher/k3s/k3s.yaml").Output()
	if err != nil {
		return errors.New("k3s runs, but its access file cannot be read")
	}
	os.Remove(g.Kubeconfig())
	return os.WriteFile(g.Kubeconfig(), macKubeconfig(out, p.kubePort), 0o600)
}

func macKubeconfig(config []byte, port int) []byte {
	return []byte(strings.ReplaceAll(string(config), "https://127.0.0.1:6443", fmt.Sprintf("https://127.0.0.1:%d", port)))
}

func (g *Guest) Addon(ctx context.Context, args ...string) ([]byte, error) {
	p := g.Current()
	if p == nil {
		return nil, errors.New("the guest is not running")
	}
	cmd := g.Command(ctx, p, append([]string{"addon"}, args...)...)
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errors.New("the add-on took too long to answer")
	}
	if err != nil {
		return nil, errors.New(strings.TrimPrefix(Explain(stderr.String()), "addon: "))
	}
	return out, nil
}
