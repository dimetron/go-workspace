package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/hostdefault"
	"go-workspace/internal/tabs"
)

// Workspace is one sandbox: a guest of its own, with its own projects, Docker,
// k3s, network rules and browser cookies. Several can run side by side.
type Workspace struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Settings guest.Settings `json:"settings"`
	Net      guest.Net      `json:"net"`
	// AutoStart has the add-ons that start with the workspace.
	AutoStart    AutoStart    `json:"autoStart"`
	DockerConfig DockerConfig `json:"dockerConfig"`
	// Access has the services that the user allows, none in a new workspace. It is
	// replaced and never changed, as copies of the workspace share it.
	Access *Access `json:"access"`
	// Identity lets it use the SSH keys and the git settings of the user.
	Identity bool `json:"identity"`
	// SSHConfig adds a copy of ~/.ssh/config to that.
	SSHConfig bool `json:"sshConfig"`
	// Shares are the folders of the Mac that it can use.
	Shares []guest.Share `json:"shares,omitempty"`
	// Forwards open with it. The slice is replaced and never changed.
	Forwards []guest.KeptForward `json:"forwards,omitempty"`
}

// Access says what may be used: Docker and k3s by programs of this computer, and
// Tailscale by the workspace itself.
type Access struct {
	Docker    bool `json:"docker"`
	K3s       bool `json:"k3s"`
	Tailscale bool `json:"tailscale"`
}

func (a *Access) of(service string) *bool {
	return map[string]*bool{"docker": &a.Docker, "k3s": &a.K3s, "tailscale": &a.Tailscale}[service]
}

// AutoStart says what starts with a workspace, if it is installed.
type AutoStart struct {
	Docker   bool `json:"docker"`
	K3s      bool `json:"k3s"`
	Registry bool `json:"registry"`
}

// of returns the switch of an add-on, or nil.
func (a *AutoStart) of(name string) *bool {
	return map[string]*bool{"docker": &a.Docker, "k3s": &a.K3s, "registry": &a.Registry}[name]
}

var errLastWorkspace = errors.New("this is the only workspace: create another one first")

// FirstWorkspace is there at the first start. It keeps its data where the app kept the data
// of its only sandbox, before there were workspaces.
const FirstWorkspace = "main"

// Config is what Workspaces needs to know.
type Config struct {
	Tool, Image, Cache string
	File               string // where the list is saved
	Home               string // for the data of the workspaces; if empty, Cache
	Emit               func(event string, data any)
}

// New returns workspaces that are not loaded yet.
func New(c Config) *Workspaces {
	if c.Emit == nil {
		c.Emit = func(string, any) {}
	}
	return &Workspaces{Config: c, guests: map[string]*guest.Guest{}}
}

// Workspaces is what the window calls. Most methods act on one workspace and
// pass the call on to its guest.
type Workspaces struct {
	Config

	mu     sync.Mutex
	list   []Workspace
	guests map[string]*guest.Guest

	host      hostdefault.Lender
	mac       guest.MacNet
	channels  channelCache
	meter     meter
	measuring sync.Mutex  // one SnapshotSpace at a time
	seen      atomic.Bool // the app's page has loaded

	asking asking
	Ask    func(workspace, folder string) bool      // may a container use a folder of the Mac?
	Choose func() (string, error)                   // a folder of the Mac, or "" for none
	Save   func(title, name string) (string, error) // where to save a file, or "" for nowhere
	// Tabs does what a program in a workspace asks of the window. It is nil without one.
	Tabs func(ctx context.Context, workspace string, r tabs.Request) tabs.Answer
}

const (
	AppName = "go-workspace"
	oldName = "go-wifi" // the first name of the app
)

var ErrNoWorkspace = errors.New("this workspace does not exist")

func Open() (*Workspaces, error) {
	tool, image, err := guest.Locate()
	if err != nil {
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	cache, config = filepath.Join(cache, AppName), filepath.Join(config, AppName)
	for _, dir := range []string{cache, config} {
		if err := adopt(filepath.Join(filepath.Dir(dir), oldName), dir); err != nil {
			return nil, err
		}
	}
	w := New(Config{
		Tool: tool, Image: image, Cache: cache,
		File: filepath.Join(config, "workspaces.json"),
		Home: filepath.Join(config, "workspaces"),
	})
	return w, w.Load()
}

// adopt moves data that the app saved under its old name.
func adopt(old, dir string) error {
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(old, dir); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (w *Workspaces) Load() error {
	b, err := os.ReadFile(w.File)
	if err == nil {
		err = json.Unmarshal(b, &w.list)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", w.File, err)
	}
	// An ID names a folder that Delete removes, so a damaged one must not pass.
	w.list = slices.DeleteFunc(w.list, func(s Workspace) bool { return !WorkspaceID.MatchString(s.ID) })
	for i := range w.list {
		// Older versions kept the local subnets with the settings.
		if s := &w.list[i]; s.Net.Plan.Mac == "" {
			s.Net.Plan.Mac = s.Settings.OldSubnets
		}
		w.list[i].Settings.OldSubnets = ""
		if w.list[i].Access == nil { // from before there was a choice
			w.list[i].Access = &Access{Docker: true, K3s: true, Tailscale: true}
		}
		if n, err := w.list[i].Net.Checked(); err != nil {
			return fmt.Errorf("%s: workspace %s: %w", w.File, w.list[i].Name, err)
		} else {
			w.list[i].Net = n
		}
	}
	if len(w.list) == 0 {
		w.list = append(w.list, Workspace{ID: FirstWorkspace, Name: "Main", Settings: guest.Settings{Network: "open"}, Access: &Access{}})
	}
	for i := range w.list {
		w.list[i].Net.Policy.AllowCluster()
	}
	return w.host.Load(filepath.Join(filepath.Dir(w.File), "mac-default.json"), func(id string) bool { return w.index(id) >= 0 })
}

func (w *Workspaces) save() error {
	b, err := json.MarshalIndent(w.list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.File), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(w.File+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(w.File+".tmp", w.File)
}

// folder holds the sockets of a workspace.
func (w *Workspaces) folder(id string) string {
	if id == FirstWorkspace {
		return w.Cache
	}
	return filepath.Join(w.Cache, "workspaces", id)
}

// data prepares the folder for the volumes and snapshots of a workspace. They
// were in the cache folder at first, which people and programs may empty.
func (w *Workspaces) data(id string) (string, error) {
	if w.Home == "" {
		return w.folder(id), nil
	}
	dir := filepath.Join(w.Home, id)
	if _, err := os.Lstat(dir); err == nil {
		// A move that was interrupted goes on.
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	} else {
		// Time Machine would copy the large files again after each change.
		// The command can hang, and the caller holds the lock.
		go func() {
			if runtime.GOOS != "darwin" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			exec.CommandContext(ctx, "/usr/bin/tmutil", "addexclusion", dir).Run()
		}()
	}
	for _, name := range []string{"system", "snapshots", "volumes"} {
		if err := adopt(filepath.Join(w.folder(id), name), filepath.Join(dir, name)); err != nil {
			return "", fmt.Errorf("the data of the workspace could not be moved: %w", err)
		}
	}
	return dir, nil
}

// Guest returns the guest of a workspace, running or not.
func (w *Workspaces) Guest(id string) (*guest.Guest, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.index(id) < 0 {
		return nil, ErrNoWorkspace
	}
	g := w.guests[id]
	if g == nil {
		home, err := w.data(id)
		if err != nil {
			return nil, err
		}
		var browse func(context.Context, tabs.Request) tabs.Answer
		if w.Tabs != nil {
			browse = func(ctx context.Context, r tabs.Request) tabs.Answer { return w.Tabs(ctx, id, r) }
		}
		g = guest.New(guest.Config{
			ID: id, Tool: w.Tool, Image: w.Image, Cache: w.Cache, Folder: w.folder(id), Home: home, Mac: &w.mac,
			Changed: func(s guest.Status) {
				w.Emit("status", State{id, s})
				if s.State == "stopped" {
					w.host.End(id, "")
				}
			},
			TrafficChanged: func() { w.Emit("traffic", State{Workspace: id}) },
			Shares:         func() []guest.Share { return w.shares(id) },
			Kept:           func() []guest.KeptForward { return w.kept(id) },
			Access:         func(service string) bool { return w.allows(id, service) },
			Need: func(ctx context.Context, sources []string, project string) error {
				return w.need(ctx, id, sources, project)
			},
			Tabs: browse,
		}, w.list[w.index(id)].Net)
		w.guests[id] = g
	}
	return g, nil
}

func (w *Workspaces) index(id string) int {
	return slices.IndexFunc(w.list, func(s Workspace) bool { return s.ID == id })
}

// State is an event about one workspace.
type State struct {
	Workspace string       `json:"workspace"`
	Status    guest.Status `json:"status"`
}

// Now is the state of all workspaces, for the app's page when it loads.
type Now struct {
	States []State `json:"states"`
	First  bool    `json:"first"` // the page loads for the first time
}

// Now returns the state of all workspaces.
func (w *Workspaces) Now() Now { return Now{First: !w.seen.Swap(true), States: w.States()} }

func (w *Workspaces) States() (all []State) {
	for _, s := range w.List() {
		if g, err := w.Guest(s.ID); err == nil {
			all = append(all, State{s.ID, g.Status()})
		}
	}
	return all
}

// List returns all workspaces.
func (w *Workspaces) List() []Workspace {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.list)
}

var (
	WorkspaceID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
	notInID     = regexp.MustCompile(`[^a-z0-9]+`)
)

// Create adds a workspace.
func (w *Workspaces) Create(name string) (Workspace, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return Workspace{}, errors.New("enter a name of at most 60 characters")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if slices.ContainsFunc(w.list, func(s Workspace) bool { return strings.EqualFold(s.Name, name) }) {
		return Workspace{}, errors.New("there is a workspace with this name")
	}
	base := strings.Trim(notInID.ReplaceAllString(strings.ToLower(name), "-"), "-")
	base = strings.Trim(cmp.Or(base, "workspace")[:min(len(cmp.Or(base, "workspace")), 20)], "-")
	s := Workspace{ID: base, Name: name, Settings: guest.Settings{Network: "open"}, Access: &Access{}}
	s.Net.Policy.AllowCluster()
	for n := 2; w.index(s.ID) >= 0; n++ {
		s.ID = fmt.Sprintf("%s-%d", base, n)
	}
	w.list = append(w.list, s)
	if err := w.save(); err != nil {
		w.list = w.list[:len(w.list)-1]
		return Workspace{}, err
	}
	w.Emit("list", nil)
	return s, nil
}

// Delete stops a workspace and deletes all its data.
func (w *Workspaces) Delete(id string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	w.mu.Lock()
	last := len(w.list) == 1
	w.mu.Unlock()
	if last {
		return errLastWorkspace
	}
	g.Stop()
	w.host.End(id, "")
	w.host.Leave(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	if i < 0 {
		return ErrNoWorkspace
	}
	if len(w.list) == 1 {
		return errLastWorkspace
	}
	w.list = slices.Delete(w.list, i, i+1)
	delete(w.guests, id)
	w.Emit("list", nil)
	err = w.save()
	for _, name := range []string{"volumes", "snapshots", "system"} {
		err = errors.Join(err, os.RemoveAll(g.Data(name)))
	}
	if id == FirstWorkspace {
		// Its folder is the cache of all workspaces.
		return errors.Join(err, os.RemoveAll(g.DockerSocket()), os.RemoveAll(g.Kubeconfig()))
	}
	return errors.Join(err, os.RemoveAll(g.Data("")), os.RemoveAll(w.folder(id)))
}

// Start boots a workspace with s, which it keeps for the next time.
func (w *Workspaces) Start(id string, s guest.Settings) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	w.mu.Lock()
	if i := w.index(id); i >= 0 {
		w.list[i].Settings = s
		err = w.save()
	}
	auto := w.autoStart(id)
	i := w.index(id)
	identity := i >= 0 && w.list[i].Identity
	config := i >= 0 && w.list[i].SSHConfig
	w.mu.Unlock()
	if started := g.Start(s); started != nil {
		return errors.Join(started, err)
	}
	if identity {
		go g.Lend(context.Background(), true, config)
	}
	go w.startAddOns(g, id, auto)
	return err
}

// autoStart needs w.mu. It lists the add-ons that start with the workspace.
func (w *Workspaces) autoStart(id string) (names []string) {
	i := w.index(id)
	for _, name := range guest.AddOnNames {
		if i >= 0 && *w.list[i].AutoStart.of(name) {
			names = append(names, name)
		}
	}
	return names
}

// startAddOns starts the add-ons that are installed, one after the other.
func (w *Workspaces) startAddOns(g *guest.Guest, id string, names []string) {
	p, ctx := g.Current(), context.Background()
	if g.Allows("tailscale") {
		if _, err := g.Addon(ctx, "tailscale", "allow"); err != nil { // for a shell; it starts below
			log.Print("tailscale: ", err)
		}
	}
	// Before all others, because it must know what came with the image.
	if _, err := g.Addon(ctx, "packages", "restore"); err != nil {
		log.Print("packages: ", err)
	}
	w.writeDockerConfig(ctx, g, id) // also for a start in a terminal
	for _, name := range guest.AddOnNames {
		g.SetJob(name, guest.Job{Busy: slices.Contains(names, name)})
	}
	for _, name := range names {
		a, err := g.AddOns(ctx)
		if err == nil && a.State(name).State != "absent" {
			err = w.addOn(ctx, g, id, name, "start")
		}
		if g.Current() != p {
			err = nil // it ended with the workspace, not by itself
		}
		g.SetJob(name, guest.Job{Failed: hostdefault.Problem(err)})
		w.Emit("addons", State{Workspace: id})
	}
	// Last, because it replaces the DNS server, and containers keep the one that
	// they start with.
	if _, err := g.Addon(ctx, "tailscale", "restore"); err != nil {
		log.Print("tailscale: ", err)
	}
}

func (w *Workspaces) allows(id, service string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	return i >= 0 && w.list[i].Access != nil && *w.list[i].Access.of(service)
}

// SetAccess decides whether a service may be used, see Access. It works at once,
// and ends the connections that are no longer allowed.
func (w *Workspaces) SetAccess(ctx context.Context, id, service string, on bool) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	if !slices.Contains(guest.Services, service) {
		return errors.New("unknown service: use docker, k3s or tailscale")
	}
	w.mu.Lock()
	i := w.index(id)
	if i < 0 {
		w.mu.Unlock()
		return ErrNoWorkspace
	}
	old, a := w.list[i].Access, Access{}
	if old != nil {
		a = *old
	}
	*a.of(service) = on
	w.list[i].Access = &a
	if err := w.save(); err != nil {
		w.list[i].Access = old
		w.mu.Unlock()
		return err
	}
	w.mu.Unlock()
	if !on && service != "tailscale" {
		w.host.End(id, service)
	}
	err = g.Admit(ctx, service)
	w.Emit("addons", State{Workspace: id})
	return err
}

// SetAutoStart decides whether an add-on starts with the workspace, the
// next time.
func (w *Workspaces) SetAutoStart(id, name string, on bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	if i < 0 {
		return ErrNoWorkspace
	}
	a := w.list[i].AutoStart
	auto := w.list[i].AutoStart.of(name)
	if auto == nil {
		return errors.New("unknown add-on")
	}
	*auto = on
	if err := w.save(); err != nil {
		w.list[i].AutoStart = a
		return err
	}
	return nil
}

// Stop shuts a workspace down.
func (w *Workspaces) Stop(id string) error {
	g, err := w.Guest(id)
	if err == nil {
		g.Stop()
	}
	return err
}

// Pause stops the programs of a workspace where they are.
func (w *Workspaces) Pause(id string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	return g.Pause()
}

// Resume lets the programs of a paused workspace go on.
func (w *Workspaces) Resume(id string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	return g.Resume()
}

func (w *Workspaces) StopAll() {
	w.mu.Lock()
	guests := make([]*guest.Guest, 0, len(w.guests))
	for _, g := range w.guests {
		guests = append(guests, g)
	}
	w.mu.Unlock()
	var all sync.WaitGroup
	for _, g := range guests {
		all.Go(g.Stop)
	}
	all.Wait()
}

// Status returns the state of a workspace.
func (w *Workspaces) Status(id string) (guest.Status, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Status{}, err
	}
	return g.Status(), nil
}

// AddOns reports the state of all add-ons.
func (w *Workspaces) AddOns(ctx context.Context, id string) (guest.AddOns, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.AddOns{}, err
	}
	p := g.Current()
	a, err := g.AddOns(ctx)
	if err == nil {
		w.host.Update(ctx, id, g, p, a)
	}
	return a, err
}

// AddOn starts, stops or removes an add-on.
func (w *Workspaces) AddOn(ctx context.Context, id, name, action string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	if !slices.Contains(guest.AddOnNames, name) || !slices.Contains([]string{"start", "stop", "remove"}, action) {
		return errors.New("unknown add-on or action")
	}
	g.SetJob(name, guest.Job{})
	if action == "remove" {
		if err := w.SetAutoStart(id, name, false); err != nil {
			return err
		}
	}
	return w.addOn(ctx, g, id, name, action)
}

// addOn runs an action of an add-on, and keeps the Mac's defaults in line.
func (w *Workspaces) addOn(ctx context.Context, g *guest.Guest, id, name, action string, version ...string) error {
	if action != "start" || len(version) > 0 {
		w.host.End(id, name)
	}
	if name == "docker" && action == "start" {
		if err := w.writeDockerConfig(ctx, g, id); err != nil {
			return err
		}
	}
	if err := g.RunAddOn(ctx, name, action, version...); err != nil {
		return err
	}
	if name == "docker" && action == "start" {
		w.dockerWorks(id)
		go func() { // it can ask the user, who may be away
			if err := g.CheckContainers(context.Background()); err != nil {
				log.Printf("workspace %s: %v", id, err)
			}
			w.Emit("addons", State{Workspace: id})
		}()
	}
	_, err := w.AddOns(ctx, id)
	return err
}

// Container starts, stops or removes one Docker container.
func (w *Workspaces) Container(ctx context.Context, id, action, name string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	return g.Container(ctx, action, name)
}

// DeleteImage deletes NAME:TAG from the registry of a workspace.
func (w *Workspaces) DeleteImage(ctx context.Context, id, image string) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	return g.DeleteImage(ctx, image)
}

// Ports lists the ports of the k3s cluster, and which are forwarded.
func (w *Workspaces) Ports(ctx context.Context, id string) (guest.Ports, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Ports{}, err
	}
	return g.Ports(ctx)
}

// Forward leads a port on 127.0.0.1 of this Mac to one in the cluster. With 0
// it chooses the port.
func (w *Workspaces) Forward(ctx context.Context, id string, target guest.Port, local int) (guest.Forward, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Forward{}, err
	}
	return g.Forward(ctx, target, local)
}

// StopForward closes such a port, for good if it was kept.
func (w *Workspaces) StopForward(id string, local int) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	if err := w.KeepForward(id, local, false); err != nil {
		return err
	}
	g.StopForward(local)
	return nil
}

// KeepForward decides whether an open port opens again with the workspace. It
// then has the same number, or none while another program uses that.
func (w *Workspaces) KeepForward(id string, local int, on bool) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	forwards := g.Forwards()
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	if i < 0 {
		return ErrNoWorkspace
	}
	before := w.list[i].Forwards
	after := slices.DeleteFunc(slices.Clone(before), func(k guest.KeptForward) bool { return k.Local == local })
	if on {
		n := slices.IndexFunc(forwards, func(f guest.Forward) bool { return f.Local == local })
		if n < 0 {
			return fmt.Errorf("port %d is not forwarded", local)
		}
		after = append(after, guest.KeptForward{Port: forwards[n].Port, Local: local})
	}
	if slices.Equal(before, after) {
		return nil
	}
	w.list[i].Forwards = after
	if err := w.save(); err != nil {
		w.list[i].Forwards = before
		return err
	}
	return nil
}

func (w *Workspaces) kept(id string) []guest.KeptForward {
	w.mu.Lock()
	defer w.mu.Unlock()
	if i := w.index(id); i >= 0 {
		return w.list[i].Forwards
	}
	return nil
}

// Terminal connects c to a new shell. Its first frame says where.
func (w *Workspaces) Terminal(c guest.Conn) error {
	first, err := c.Receive()
	if err != nil {
		return nil // closed before it was used
	}
	if len(first) == 0 || first[0] != guest.FrameOpen {
		return errors.New("the terminal did not say where to start")
	}
	id, project, _ := strings.Cut(string(first[1:]), "/")
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	return g.Terminal(c, guest.Workdir(project))
}
