package guest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Share is a folder of the Mac that a workspace can use, under the same path.
type Share struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	Problem  string `json:"problem,omitempty"` // why it is not there now; not saved
}

// Within reports whether path is dir or something in it.
func Within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// OnMac reports whether a path that a container asks for means the Mac. Others,
// such as /var/run/docker.sock and /tmp, are those of the workspace.
func OnMac(path string) bool {
	return slices.ContainsFunc(hostFolders, func(dir string) bool { return Within(path, dir) })
}

// CanShare says why a folder must stay on the Mac, if it must. The home folder
// as a whole, its Library and its hidden folders hold passwords and keys.
func CanShare(path string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(HostPath(path))
	if err != nil {
		return fmt.Errorf("%s is not a folder on "+HostName+"", path)
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a folder on "+HostName+"", path)
	}
	if runtime.GOOS == "windows" { // it tells no difference between upper and lower case
		if home, err = filepath.EvalSymlinks(home); err != nil {
			return err
		}
		path = real
	}
	home, path, real = GuestPath(home), GuestPath(path), GuestPath(real)
	for _, p := range []string{path, real} {
		switch {
		case !OnMac(p) || strings.Count(p, "/") < 2:
			return fmt.Errorf("only folders in %s can be shared, not %s", hostFoldersAre, p)
		case Within(home, p):
			return fmt.Errorf("%s contains your whole home folder, with its passwords and keys: choose a folder in it", p)
		}
		if in, ok := strings.CutPrefix(p, home+"/"); ok {
			if first, _, _ := strings.Cut(in, "/"); first == "Library" || first == "AppData" || strings.HasPrefix(first, ".") {
				return fmt.Errorf("%s stays on "+HostName+": hidden folders and the Library can hold passwords and keys", home+"/"+first)
			}
		}
	}
	return nil
}

// ShareProblems notes in list why folders are not there.
func (g *Guest) ShareProblems(list []Share) []Share {
	g.sharing.Lock()
	defer g.sharing.Unlock()
	for i := range list {
		list[i].Problem = g.unshared[list[i].Path]
	}
	return list
}

// AddShare mounts a folder if the guest runs, and calls save if that worked.
func (g *Guest) AddShare(ctx context.Context, s Share, save func() error) error {
	g.sharing.Lock()
	defer g.sharing.Unlock()
	var replaced bool
	for _, o := range g.Shares() {
		switch {
		case o == s && g.unshared[s.Path] == "":
			return nil
		case o.Path == s.Path:
			replaced = g.unshared[s.Path] == "" // else it is not there, such as a disk that was not plugged in
		case Within(s.Path, o.Path):
			return fmt.Errorf("%s is shared already, with %s", s.Path, o.Path)
		case Within(o.Path, s.Path):
			return fmt.Errorf("stop sharing %s first, which is a part of it", o.Path)
		}
	}
	if p := g.Current(); p != nil {
		if replaced {
			if err := g.unmount(ctx, p, s.Path); err != nil {
				return err
			}
		}
		if err := g.mount(ctx, p, s); err != nil {
			return err
		}
	}
	delete(g.unshared, s.Path)
	return save()
}

// RemoveShare takes a folder away, and calls save if that worked.
func (g *Guest) RemoveShare(ctx context.Context, path string, save func() error) error {
	g.sharing.Lock()
	defer g.sharing.Unlock()
	if !slices.ContainsFunc(g.Shares(), func(s Share) bool { return s.Path == path }) {
		return fmt.Errorf("%s is not shared", path)
	}
	if p := g.Current(); p != nil && g.unshared[path] == "" {
		if err := g.unmount(ctx, p, path); err != nil {
			return err
		}
	}
	delete(g.unshared, path)
	return save()
}

// mountArgs makes each user of the guest the owner of the files. On the Mac
// they stay those of the Mac user. Docker Desktop does the same.
func mountArgs(p *Process, s Share, real string) []string {
	args := []string{"mount", "add", "-S", p.Socket(), "-type", "bind", "-perms", "caller", "-src", real, "-dst", s.Path}
	if s.ReadOnly {
		args = append(args, "-ro")
	}
	return args
}

func (g *Guest) mount(ctx context.Context, p *Process, s Share) error {
	if err := CanShare(s.Path); err != nil { // it can have changed since it was saved
		return err
	}
	real, err := filepath.EvalSymlinks(HostPath(s.Path))
	if err != nil {
		return err
	}
	if needsServing {
		return g.serve(p, s, real)
	}
	return g.mounting(ctx, mountArgs(p, s, real), "%s could not be shared: %s", s.Path)
}

func (g *Guest) unmount(ctx context.Context, p *Process, path string) error {
	if needsServing {
		return p.unserve(path)
	}
	return g.mounting(ctx, []string{"mount", "rm", "-S", p.Socket(), path}, "%s is in use: stop the containers and close the shells that use it (%s)", path)
}

func (g *Guest) mounting(ctx context.Context, args []string, problem, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := g.helper(ctx, args...).CombinedOutput(); err != nil {
		// The whole answer, and errors such as a helper that cannot be run,
		// which leave out empty.
		log.Printf("workspace %s: %s: %v: %s", g.ID, strings.Join(args[:2], " "), err, strings.TrimSpace(string(out)))
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf(problem, path, lines[len(lines)-1])
	}
	return nil
}

// mountAll puts the shared folders into a guest that has just started.
func (g *Guest) mountAll(p *Process) {
	if g.Shares == nil {
		return
	}
	g.sharing.Lock()
	defer g.sharing.Unlock()
	g.unshared = map[string]string{}
	for _, s := range g.Shares() {
		if err := g.mount(context.Background(), p, s); err != nil {
			log.Print("shared folder: ", err)
			g.unshared[s.Path] = err.Error()
		}
	}
}

// --- Docker on the Mac ---

// dockerDoor is the Docker socket on the Mac. It passes everything on to the
// Docker of the guest. If a container needs a folder of the Mac that is not
// shared, it has it shared first, as Docker would mount an empty one.
type dockerDoor struct {
	target string // the Docker socket of the guest
	need   func(ctx context.Context, sources []string, project string) error
	proxy  *httputil.ReverseProxy
}

func newDockerDoor(target string, need func(context.Context, []string, string) error) *dockerDoor {
	return &dockerDoor{target: target, need: need, proxy: &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: "docker"})
			r.Out.Host = r.In.Host
		},
		Transport: &http.Transport{DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", target)
		}},
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			dockerError(w, http.StatusBadGateway, errors.New("Docker does not answer in this workspace: start it in the Containers screen"))
		},
	}}
}

func dockerError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"message": "go-workspace: " + err.Error()})
}

var (
	createsContainer = regexp.MustCompile(`^(/v[0-9.]+)?/containers/create$`)
	startsContainer  = regexp.MustCompile(`^(/v[0-9.]+)?/containers/([A-Za-z0-9_.-]+)/(re)?start$`)
)

func (d *dockerDoor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var spec containerSpec
		if createsContainer.MatchString(r.URL.Path) {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
			if err != nil {
				dockerError(w, http.StatusBadRequest, err)
				return
			}
			json.Unmarshal(body, &spec) // Docker reports what is wrong with it
			body = knowsMac(translate(body))
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		} else if m := startsContainer.FindStringSubmatch(r.URL.Path); m != nil {
			spec = d.inspect(r.Context(), m[2])
		}
		if sources, project := spec.sources(); len(sources) > 0 {
			if err := d.need(r.Context(), sources, project); err != nil {
				dockerError(w, http.StatusForbidden, err)
				return
			}
		}
	}
	d.proxy.ServeHTTP(w, r)
}

func (d *dockerDoor) inspect(ctx context.Context, name string) (spec containerSpec) {
	var got struct {
		Config     struct{ Labels map[string]string }
		HostConfig hostConfig
		State      containerState
	}
	d.ask(ctx, http.MethodGet, "/containers/"+name+"/json", &got) // a start of it says what is wrong
	return containerSpec{Labels: got.Config.Labels, HostConfig: got.HostConfig, State: got.State}
}

const macName = "host.docker.internal"

// knowsMac adds the name of the Mac to a request for a container, unless it
// says itself what the name means. The DNS server of the guest knows the name,
// but WiFi, a phone or Tailscale can replace that one.
func knowsMac(body []byte) []byte {
	var all, host map[string]json.RawMessage
	if json.Unmarshal(body, &all) != nil || all == nil {
		return body
	}
	if raw := all["HostConfig"]; raw != nil && json.Unmarshal(raw, &host) != nil {
		return body
	}
	if host == nil {
		host = map[string]json.RawMessage{}
	}
	var hosts []string
	var mode string
	if raw := host["ExtraHosts"]; raw != nil && json.Unmarshal(raw, &hosts) != nil {
		return body
	}
	json.Unmarshal(host["NetworkMode"], &mode)
	if strings.HasPrefix(mode, "container:") || slices.ContainsFunc(hosts, func(h string) bool {
		return strings.HasPrefix(h, macName+":") || strings.HasPrefix(h, macName+"=")
	}) {
		return body // a container in the network of another one has the names of that one
	}
	var err error
	if host["ExtraHosts"], err = json.Marshal(append(hosts, macName+":host-gateway")); err != nil {
		return body
	}
	if all["HostConfig"], err = json.Marshal(host); err != nil {
		return body
	}
	if changed, err := json.Marshal(all); err == nil {
		return changed
	}
	return body
}

type containerSpec struct {
	Labels     map[string]string
	HostConfig hostConfig
	State      containerState
}

type containerState struct {
	Running, Restarting bool
	Error               string // why it could not start
}

// wanted reports whether Docker runs the container or tried to.
func (c containerSpec) wanted() bool {
	return c.State.Running || c.State.Restarting || c.State.Error != "" && !slices.Contains([]string{"", "no"}, c.HostConfig.RestartPolicy.Name)
}

type hostConfig struct {
	Binds         []string
	Mounts        []struct{ Type, Source string }
	RestartPolicy struct{ Name string }
}

// cutBind splits what docker run -v takes, such as /a:/b:ro or C:\a:/b.
func cutBind(bind string) (source, rest string) {
	drive := 0
	if GuestPath(bind) != bind {
		drive = 2
	}
	source, rest, _ = strings.Cut(bind[drive:], ":")
	return bind[:drive] + source, rest
}

// sources lists the paths of the Mac that a container uses, and the folder of
// its Compose project.
func (c containerSpec) sources() (paths []string, project string) {
	for _, b := range c.HostConfig.Binds {
		source, _ := cutBind(b)
		paths = append(paths, source)
	}
	for _, m := range c.HostConfig.Mounts {
		if m.Type == "bind" {
			paths = append(paths, m.Source)
		}
	}
	for i := range paths {
		paths[i] = path.Clean(GuestPath(paths[i]))
	}
	return slices.DeleteFunc(paths, func(p string) bool { return !OnMac(p) }), GuestPath(c.Labels["com.docker.compose.project.working_dir"])
}

// CheckContainers has the folders shared that existing containers need, and
// starts those again that had to do without. Docker starts containers by itself
// when it starts. Those requests do not pass the door, and where a folder is
// missing, Docker makes an empty one.
func (g *Guest) CheckContainers(ctx context.Context) error {
	p := g.Current()
	if p == nil || g.Need == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-p.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	d := newDockerDoor(p.dockerSocket(), g.Need)
	defer d.close()
	return d.check(ctx, g.present)
}

// present reports whether a path of the Mac is in the guest now.
func (g *Guest) present(path string) bool {
	g.sharing.Lock()
	defer g.sharing.Unlock()
	return slices.ContainsFunc(g.Shares(), func(s Share) bool { return Within(path, s.Path) && g.unshared[s.Path] == "" })
}

func (d *dockerDoor) close() { d.proxy.Transport.(*http.Transport).CloseIdleConnections() }

func (d *dockerDoor) check(ctx context.Context, present func(string) bool) error {
	var all []struct {
		ID    string `json:"Id"`
		Names []string
	}
	if err := d.ask(ctx, http.MethodGet, "/containers/json?all=1", &all); err != nil {
		return err
	}
	// First find all that lack something: sharing a project for one container
	// also helps the others, but they need a new start as well.
	type lacking struct {
		id, name, project string
		sources           []string
	}
	var list []lacking
	for _, c := range all {
		spec := d.inspect(ctx, c.ID)
		sources, project := spec.sources()
		sources = slices.DeleteFunc(sources, present)
		if len(sources) > 0 && spec.wanted() {
			list = append(list, lacking{c.ID, strings.TrimPrefix(strings.Join(c.Names, " "), "/"), project, sources})
		}
	}
	var errs []error
	for _, c := range list {
		// One by one: a folder that must stay on the Mac does not keep the others
		// from a container that runs already.
		var got []string
		for _, source := range c.sources {
			if err := d.need(ctx, []string{source}, c.project); err != nil {
				errs = append(errs, fmt.Errorf("container %s: %w", c.name, err))
			} else {
				got = append(got, source)
			}
		}
		if len(got) == 0 {
			continue
		}
		if err := d.ask(ctx, http.MethodPost, "/containers/"+c.id+"/restart", nil); err != nil {
			errs = append(errs, fmt.Errorf("container %s did not start again: %w", c.name, err))
			continue
		}
		log.Printf("container %s started again, now with %s", c.name, strings.Join(got, ", "))
	}
	return errors.Join(errs...)
}

// ask sends a request to Docker.
func (d *dockerDoor) ask(ctx context.Context, method, path string, answer any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	resp, err := d.proxy.Transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var problem struct{ Message string }
		json.NewDecoder(resp.Body).Decode(&problem)
		return errors.New(cmp.Or(problem.Message, resp.Status))
	}
	if answer == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(answer)
}

// openDoor serves the Docker socket of the Mac until the guest ends.
func (g *Guest) openDoor(p *Process) error {
	socket := g.DockerSocket()
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		l.Close()
		return err
	}
	need := g.Need
	if need == nil {
		need = func(context.Context, []string, string) error { return nil }
	}
	s := &http.Server{Handler: g.guarded(newDockerDoor(p.dockerSocket(), need)), ErrorLog: log.New(io.Discard, "", 0)}
	go s.Serve(l)
	go func() {
		<-p.done
		s.Close()
	}()
	return nil
}
