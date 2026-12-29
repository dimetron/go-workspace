// Package hostdefault lends the Docker and k3s of one workspace to the docker and
// kubectl commands of the Mac, and takes them back.
package hostdefault

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"go-workspace/app/internal/guest"
)

// One workspace can lend its Docker and k3s to this Mac: `docker` and `kubectl`
// in any Mac terminal then use them. For that, a context named go-workspace
// exists and is the current one while Docker or k3s runs. When it stops, the
// context goes away and the previous one is current again, so the Mac is never
// left with a default that leads nowhere.

const (
	contextName      = "go-workspace"
	dockerCLITimeout = 10 * time.Second
	defaultContext   = "default" // Docker's own, which always exists
)

// State tells which workspace this Mac uses, and what that has led to.
type State struct {
	Workspace string `json:"workspace"` // empty if none
	Docker    Part   `json:"docker"`
	Kube      Part   `json:"kube"`
}

// Part is the default of docker or kubectl on this Mac.
type Part struct {
	Ours     bool   `json:"ours"`    // the workspace is the default now
	Current  string `json:"current"` // the name of the current context
	Previous string `json:"previous,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// loan is what to put back.
type loan struct {
	Previous string `json:"previous"`
	File     string `json:"file,omitempty"` // the kubeconfig that was changed
}

// Lender is saved at every step, so that it can be undone after a crash.
type Lender struct {
	mu   sync.Mutex
	file string

	Workspace string `json:"workspace"`
	Docker    *loan  `json:"docker,omitempty"`
	Kube      *loan  `json:"kube,omitempty"`

	dockerProblem, kubeProblem string
}

// Load reads the saved state. Loans of an earlier run of the app have ended
// with it, so it takes them back.
func (h *Lender) Load(file string, exists func(id string) bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.file = file
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, h)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if !exists(h.Workspace) {
		h.Workspace = ""
	}
	h.endDocker()
	h.endKube()
	return nil
}

func (h *Lender) save() error {
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(h.file, b)
}

// writeFile replaces a file in one step. Only the user can read it.
func writeFile(name string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	t, err := os.CreateTemp(filepath.Dir(name), filepath.Base(name)+".*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = t.Write(b)
	if err = errors.Join(err, t.Sync(), t.Close()); err != nil {
		return err
	}
	return os.Rename(t.Name(), name)
}

// Update brings the Mac in line with g, whose add-ons are in state a.
func (h *Lender) Update(ctx context.Context, id string, g *guest.Guest, p *guest.Process, a guest.AddOns) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Workspace != id {
		return
	}
	if p == nil || g.Current() != p { // a is out of date
		h.endDocker()
		h.endKube()
		return
	}
	may := func(name string) string {
		if !g.Allows(name) {
			return "stopped"
		}
		return a.State(name).State
	}
	switch may("docker") {
	case "running":
		if h.Docker == nil {
			h.dockerProblem = Problem(h.lendDocker(ctx, "unix://"+g.DockerSocket()))
		}
	case "stopped", "absent":
		h.endDocker()
	}
	switch may("k3s") {
	case "running":
		if h.Kube == nil {
			err := g.SaveKubeconfig(ctx) // k3s may have been started in a terminal
			if err == nil {
				err = h.lendKube(g.Kubeconfig())
			}
			h.kubeProblem = Problem(err)
		}
	case "stopped", "absent":
		h.endKube()
	}
}

func Problem(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// End takes back what the workspace id has lent. An empty part means both.
func (h *Lender) End(id, part string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Workspace != id {
		return
	}
	if part == "" || part == "docker" {
		h.endDocker()
	}
	if part == "" || part == "k3s" {
		h.endKube()
	}
}

// Choose makes id the workspace that this Mac uses, or none if it is empty.
func (h *Lender) Choose(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Workspace == id {
		return nil
	}
	h.endDocker()
	h.endKube()
	if h.Docker != nil || h.Kube != nil {
		return errors.New(cmp.Or(h.dockerProblem, h.kubeProblem))
	}
	h.Workspace = id
	return h.save()
}

// Leave forgets the choice of a workspace that is being deleted.
func (h *Lender) Leave(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Workspace == id {
		h.Workspace = ""
		h.save()
	}
}

func (h *Lender) State(ctx context.Context) State {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := State{Workspace: h.Workspace, Docker: Part{Problem: h.dockerProblem}, Kube: Part{Problem: h.kubeProblem}}
	if h.Docker != nil {
		s.Docker.Previous = h.Docker.Previous
	}
	if h.Kube != nil {
		s.Kube.Previous = h.Kube.Previous
	}
	if h.Workspace == "" {
		return s // nobody asks, so do not run programs
	}
	var err error
	if s.Docker.Current, err = dockerCLI(ctx, "context", "show"); err != nil && s.Docker.Problem == "" {
		s.Docker.Problem = err.Error()
	}
	if file, err := kubeconfigFile(); err != nil {
		s.Kube.Problem = cmp.Or(s.Kube.Problem, err.Error())
	} else if c, err := readKube(file); err != nil {
		s.Kube.Problem = cmp.Or(s.Kube.Problem, err.Error())
	} else {
		s.Kube.Current = c.current()
	}
	s.Docker.Ours = h.Docker != nil && s.Docker.Current == contextName
	s.Kube.Ours = h.Kube != nil && s.Kube.Current == contextName
	return s
}

// --- Docker ---

var errNoDocker = errors.New("the docker command is not installed on this Mac. Install it with `brew install docker`")

// DockerProgram finds docker. An app does not get the PATH of a terminal.
func DockerProgram() (string, error) {
	home, _ := os.UserHomeDir()
	for _, name := range []string{"docker", "/opt/homebrew/bin/docker", "/usr/local/bin/docker",
		filepath.Join(home, ".orbstack/bin/docker"), filepath.Join(home, ".rd/bin/docker"),
		"/Applications/Docker.app/Contents/Resources/bin/docker"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errNoDocker
}

func dockerCLI(ctx context.Context, args ...string) (string, error) {
	program, err := DockerProgram()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, dockerCLITimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	// These would take the place of the context that the user has chosen.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "DOCKER_HOST=") || strings.HasPrefix(v, "DOCKER_CONTEXT=")
	})
	stderr := &guest.Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("docker: %s", cmp.Or(strings.TrimSpace(stderr.String()), err.Error()))
	}
	return strings.TrimSpace(string(out)), nil
}

func (h *Lender) lendDocker(ctx context.Context, host string) error {
	previous, err := dockerCLI(ctx, "context", "show")
	if err != nil {
		return err
	}
	if previous == contextName {
		previous = defaultContext
	}
	action := "create"
	if _, err := dockerCLI(ctx, "context", "inspect", contextName); err == nil {
		action = "update"
	}
	if _, err := dockerCLI(ctx, "context", action, contextName, "--description", "Docker in the go-workspace app", "--docker", "host="+host); err != nil {
		return err
	}
	h.Docker = &loan{Previous: previous}
	if err = h.save(); err == nil {
		_, err = dockerCLI(ctx, "context", "use", contextName)
	}
	if err != nil {
		h.endDocker()
	}
	return err
}

// endDocker leaves a context alone that the user has chosen in the meantime.
func (h *Lender) endDocker() {
	h.dockerProblem = ""
	if h.Docker == nil {
		return
	}
	ctx := context.Background()
	current, err := dockerCLI(ctx, "context", "show")
	if err == nil && current == contextName {
		if _, err = dockerCLI(ctx, "context", "use", h.Docker.Previous); err != nil { // it is gone
			_, err = dockerCLI(ctx, "context", "use", defaultContext)
		}
	}
	if err == nil {
		_, err = dockerCLI(ctx, "context", "rm", contextName)
	}
	if err != nil {
		_, missing := dockerCLI(ctx, "context", "inspect", contextName)
		if missing == nil || !strings.Contains(missing.Error(), "not found") {
			h.dockerProblem = "the previous Docker context is not back: " + err.Error()
			return
		}
	}
	h.Docker = nil
	h.dockerProblem = Problem(h.save())
}

// --- Kubernetes ---

// kubeconfigFile returns the file that kubectl uses.
func kubeconfigFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	file := filepath.Join(home, ".kube", "config")
	if l := slices.DeleteFunc(filepath.SplitList(os.Getenv("KUBECONFIG")), func(s string) bool { return s == "" }); len(l) > 1 {
		return "", errors.New("KUBECONFIG names several files, so it is not clear which one to change")
	} else if len(l) == 1 {
		file = l[0]
	}
	if target, err := filepath.EvalSymlinks(file); err == nil {
		file = target // replace the file, not a link to it
	}
	return file, nil
}

// kubeFile is a kubeconfig. It keeps what it does not know, and comments.
type kubeFile struct {
	doc  yaml.Node
	root *yaml.Node
}

func readKube(file string) (*kubeFile, error) {
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	c := &kubeFile{}
	d := yaml.NewDecoder(bytes.NewReader(b))
	switch err := d.Decode(&c.doc); {
	case errors.Is(err, io.EOF): // empty
		c.doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	case err != nil:
		return nil, fmt.Errorf("%s is not valid: %w", file, err)
	case d.Decode(new(yaml.Node)) != io.EOF:
		return nil, fmt.Errorf("%s holds more than one document", file)
	}
	c.root = c.doc.Content[0]
	if c.root.Kind == yaml.ScalarNode && c.root.Tag == "!!null" {
		*c.root = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	if c.root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s is not a kubeconfig", file)
	}
	return c, nil
}

// get returns the value of a key in a mapping, or nil.
func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func set(m *yaml.Node, key string, value *yaml.Node) {
	if old := get(m, key); old != nil {
		*old = *value
		return
	}
	m.Content = append(m.Content, text(key), value)
}

func text(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func (c *kubeFile) current() string {
	if n := get(c.root, "current-context"); n != nil {
		return n.Value
	}
	return ""
}

func (c *kubeFile) use(context string) { set(c.root, "current-context", text(context)) }

// has reports whether there is a context with this name.
func (c *kubeFile) has(context string) bool {
	l := get(c.root, "contexts")
	return l != nil && slices.ContainsFunc(l.Content, func(n *yaml.Node) bool { return named(n, context) })
}

func named(entry *yaml.Node, name string) bool {
	n := get(entry, "name")
	return n != nil && n.Value == name
}

var kubeLists = []struct{ list, field string }{{"clusters", "cluster"}, {"users", "user"}, {"contexts", "context"}}

// remove deletes our entries.
func (c *kubeFile) remove() {
	for _, k := range kubeLists {
		if l := get(c.root, k.list); l != nil && l.Kind == yaml.SequenceNode {
			l.Content = slices.DeleteFunc(l.Content, func(n *yaml.Node) bool { return named(n, contextName) })
		}
	}
}

// add puts the only cluster and user of another file under our name.
func (c *kubeFile) add(from *kubeFile) error {
	c.remove()
	for _, k := range kubeLists {
		value := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if k.list == "contexts" {
			set(value, "cluster", text(contextName))
			set(value, "user", text(contextName))
		} else {
			l := get(from.root, k.list)
			if l == nil || len(l.Content) != 1 || get(l.Content[0], k.field) == nil {
				return errors.New("the access file of k3s is incomplete")
			}
			value = get(l.Content[0], k.field)
		}
		entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		set(entry, "name", text(contextName))
		set(entry, k.field, value)
		l := get(c.root, k.list)
		if l == nil || l.Kind != yaml.SequenceNode {
			if l != nil && l.Tag != "!!null" {
				return fmt.Errorf("%s in the kubeconfig is not a list", k.list)
			}
			set(c.root, k.list, &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
			l = get(c.root, k.list)
		}
		l.Style = 0 // not on one line, as in "clusters: []"
		l.Content = append(l.Content, entry)
	}
	for key, value := range map[string]string{"apiVersion": "v1", "kind": "Config"} {
		if get(c.root, key) == nil {
			set(c.root, key, text(value))
		}
	}
	return nil
}

func (c *kubeFile) write(file string) error {
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := errors.Join(e.Encode(&c.doc), e.Close()); err != nil {
		return err
	}
	return writeFile(file, b.Bytes())
}

// changeKube changes a kubeconfig while holding the lock that kubectl uses.
func changeKube(file string, change func(*kubeFile) error) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	lock := file + ".lock"
	for try := 0; ; try++ {
		l, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0)
		if err == nil {
			l.Close()
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if try == 20 {
			return fmt.Errorf("another program is changing the kubeconfig. If not, delete %s", lock)
		}
		time.Sleep(100 * time.Millisecond)
	}
	defer os.Remove(lock)
	c, err := readKube(file)
	if err == nil {
		err = change(c)
	}
	if err != nil {
		return err
	}
	return c.write(file)
}

func (h *Lender) lendKube(access string) error {
	file, err := kubeconfigFile()
	if err != nil {
		return err
	}
	from, err := readKube(access)
	if err != nil {
		return err
	}
	return changeKube(file, func(c *kubeFile) error {
		if b, err := os.ReadFile(file); err == nil {
			if err := writeFile(file+"."+contextName+"-backup", b); err != nil {
				return err
			}
		}
		previous := c.current()
		if previous == contextName {
			previous = ""
		}
		if err := c.add(from); err != nil {
			return err
		}
		c.use(contextName)
		h.Kube = &loan{Previous: previous, File: file}
		return h.save()
	})
}

// endKube leaves a context alone that the user has chosen in the meantime.
func (h *Lender) endKube() {
	h.kubeProblem = ""
	if h.Kube == nil {
		return
	}
	if _, err := os.Stat(h.Kube.File); !errors.Is(err, fs.ErrNotExist) {
		err := changeKube(h.Kube.File, func(c *kubeFile) error {
			c.remove()
			if c.current() == contextName {
				if !c.has(h.Kube.Previous) {
					h.Kube.Previous = ""
				}
				c.use(h.Kube.Previous)
			}
			return nil
		})
		if err != nil {
			h.kubeProblem = "the previous kubectl context is not back: " + err.Error()
			return
		}
	}
	h.Kube = nil
	h.kubeProblem = Problem(h.save())
}
