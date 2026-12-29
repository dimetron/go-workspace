package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"go-workspace/app/internal/guest"
)

// DockerConfig is the daemon.json of a workspace's Docker. The app keeps it, as
// /etc in the guest is new at each start, and writes it before Docker starts.
type DockerConfig struct {
	Text string `json:"text"` // empty for Docker's defaults
	// Worked is the last text with which Docker has started, if Known.
	Worked string `json:"worked"`
	Known  bool   `json:"known"`
}

const (
	daemonFile      = "/etc/docker/daemon.json"
	maxDockerConfig = 64 << 10
)

// ownedByApp says why an option is not the user's. The addon command gives most
// of them to dockerd, which refuses to start if the file has them as well.
var ownedByApp = map[string]string{
	"hosts":                        "the app reaches Docker at its usual socket",
	"group":                        "the app reaches Docker at its usual socket",
	"pidfile":                      "the app uses it to stop Docker",
	"data-root":                    "Docker's data is in a volume of the workspace",
	"exec-root":                    "it belongs to the containerd that Docker shares with k3s",
	"runtimes":                     "containers need crun here",
	"default-runtime":              "containers need crun here",
	"containerd":                   "Docker shares its containerd with k3s",
	"containerd-namespace":         "Docker shares its images with k3s",
	"containerd-plugins-namespace": "Docker shares its containerd with k3s",
	"storage-driver":               "Docker shares its images with k3s",
}

// checkDockerConfig returns text without the space around it, or what is wrong.
func checkDockerConfig(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	if len(text) > maxDockerConfig {
		return "", errors.New("this is too long for a Docker configuration")
	}
	var options map[string]json.RawMessage
	d := json.NewDecoder(strings.NewReader(text))
	if err := d.Decode(&options); err != nil {
		if e, ok := errors.AsType[*json.SyntaxError](err); ok {
			before := text[:max(min(int(e.Offset), len(text))-1, 0)] // up to the wrong character
			return "", fmt.Errorf("line %d is not valid JSON: %w", 1+strings.Count(before, "\n"), err)
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return "", errors.New("the JSON is not complete, a bracket or quote is missing at the end")
		}
		return "", errors.New(`the configuration must be a JSON object, such as {"debug": true}`)
	}
	if options == nil || d.More() {
		return "", errors.New(`the configuration must be one JSON object, such as {"debug": true}`)
	}
	for key, why := range ownedByApp {
		if _, ok := options[key]; ok {
			return "", fmt.Errorf("%q cannot be set here: %s", key, why)
		}
	}
	var features map[string]json.RawMessage
	if json.Unmarshal(options["features"], &features) == nil && features["containerd-snapshotter"] != nil {
		return "", errors.New(`the feature "containerd-snapshotter" cannot be set here: Docker shares its images with k3s`)
	}
	return text, nil
}

func (w *Workspaces) dockerConfig(id string) (c DockerConfig) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if i := w.index(id); i >= 0 {
		c = w.list[i].DockerConfig
	}
	return c
}

func (w *Workspaces) setDockerConfig(id string, c DockerConfig) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	if i < 0 {
		return ErrNoWorkspace
	}
	old := w.list[i].DockerConfig
	if old == c {
		return nil
	}
	w.list[i].DockerConfig = c
	if err := w.save(); err != nil {
		w.list[i].DockerConfig = old
		return err
	}
	return nil
}

// configOp is held while writing, so that the last text is the one that stays:
// the boot and the user can both start Docker.
var configOp sync.Mutex

// writeDockerConfig brings the guest's file in line with what the app keeps.
func (w *Workspaces) writeDockerConfig(ctx context.Context, g *guest.Guest, id string) error {
	p := g.Current()
	if p == nil {
		return errors.New("the workspace is not running")
	}
	configOp.Lock()
	defer configOp.Unlock()
	ctx, cancel := context.WithTimeout(ctx, guest.ValidationTimeout)
	defer cancel()
	if text := w.dockerConfig(id).Text; text != "" {
		return g.WriteFile(ctx, p, daemonFile, text+"\n")
	}
	if err := g.Command(ctx, p, "rm", "-f", daemonFile).Run(); err != nil {
		return errors.New("cannot reset the Docker configuration in the workspace")
	}
	return nil
}

// dockerWorks notes that Docker has started with its present configuration.
func (w *Workspaces) dockerWorks(id string) {
	c := w.dockerConfig(id)
	w.setDockerConfig(id, DockerConfig{c.Text, c.Text, true}) // only an offer to go back depends on it
}

// SetDockerConfig saves the configuration of a workspace's Docker, and restarts
// Docker if it runs, which stops its containers.
func (w *Workspaces) SetDockerConfig(ctx context.Context, id, text string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	if text, err = checkDockerConfig(text); err != nil {
		return err
	}
	state := ""
	if p := g.Current(); p != nil {
		a, err := g.AddOns(ctx)
		if err != nil {
			return err
		}
		if state = a.State("docker").State; state != "absent" && text != "" {
			// After a start of the workspace, dockerd is there only once Docker
			// has started.
			if g.Command(ctx, p, "sh", "-c", "command -v dockerd").Run() == nil {
				if err := g.ValidateDockerConfig(ctx, p, text); err != nil {
					return err
				}
			}
		}
	}
	c := w.dockerConfig(id)
	c.Text = text
	if err := w.setDockerConfig(id, c); err != nil {
		return err
	}
	if state != "running" && state != "starting" {
		return nil // it applies at the next start
	}
	g.SetJob("docker", guest.Job{})
	if err := w.addOn(ctx, g, id, "docker", "stop"); err != nil {
		return err
	}
	return w.addOn(ctx, g, id, "docker", "start")
}

// DockerConfig returns the configuration of a workspace's Docker.
func (w *Workspaces) DockerConfig(id string) (DockerConfig, error) {
	if _, err := w.Guest(id); err != nil {
		return DockerConfig{}, err
	}
	return w.dockerConfig(id), nil
}

// RestoreDockerConfig goes back to the last configuration that worked, and
// starts Docker with it.
func (w *Workspaces) RestoreDockerConfig(ctx context.Context, id string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	c := w.dockerConfig(id)
	if !c.Known {
		return errors.New("there is no earlier configuration")
	}
	c.Text = c.Worked
	if err := w.setDockerConfig(id, c); err != nil {
		return err
	}
	if g.Current() == nil {
		return nil
	}
	g.SetJob("docker", guest.Job{})
	return w.addOn(ctx, g, id, "docker", "start")
}
