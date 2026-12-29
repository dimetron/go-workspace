package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// macHome makes a temporary home folder with a project in it. It is in /Users,
// as only that can be shared.
func macHome(t *testing.T) string {
	t.Helper()
	cache, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	wd, _ := os.Getwd()
	if !Within(wd, "/Users") {
		t.Skip("needs a checkout in /Users, not in ", cache)
	}
	home, err := os.MkdirTemp(wd, "home-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	for _, dir := range []string{"project/data", ".ssh", "Library/x"} {
		os.MkdirAll(filepath.Join(home, dir), 0o755)
	}
	os.WriteFile(filepath.Join(home, "project/config.yaml"), nil, 0o644)
	os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "innocent"))
	return home
}

func TestCanShare(t *testing.T) {
	home := macHome(t)
	for path, want := range map[string]bool{
		"project": true, "project/data": true, "": false, "..": false, ".ssh": false, "Library/x": false,
		"innocent": false, "absent": false, "project/config.yaml": false,
	} {
		if err := CanShare(filepath.Join(home, path)); (err == nil) != want {
			t.Errorf("%q: %v", path, err)
		}
	}
	for _, path := range []string{"/", "/Users", "/etc", "/private/tmp"} {
		if CanShare(path) == nil {
			t.Error("would share", path)
		}
	}
}

func TestDockerDoor(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "door")
	if err != nil {
		t.Skip(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "guest"))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	var created string
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.52/containers/create":
			b, _ := io.ReadAll(r.Body)
			created = string(b)
			w.WriteHeader(http.StatusCreated)
		case "/containers/old/json":
			io.WriteString(w, `{"Config":{"Labels":{"com.docker.compose.project.working_dir":"/Users/a/p"}},"HostConfig":{"Binds":["/Users/a/p/x:/x:ro"]}}`)
		case "/v1.52/containers/old/attach": // both directions, as docker run -i
			c, rw, _ := http.NewResponseController(w).Hijack()
			io.WriteString(c, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			io.Copy(c, rw) // until the client has sent everything
			io.WriteString(c, "bye")
			c.Close()
		}
	}))
	var needed []string
	var project string
	var refuse error
	door := newDockerDoor(filepath.Join(dir, "guest"), func(_ context.Context, s []string, p string) error {
		needed, project = s, p
		return refuse
	})
	front, err := net.Listen("unix", filepath.Join(dir, "mac"))
	if err != nil {
		t.Skip(err)
	}
	defer front.Close()
	go http.Serve(front, door)
	dial := func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("unix", filepath.Join(dir, "mac"))
	}
	client := http.Client{Transport: &http.Transport{DialContext: dial}}
	post := func(path, body string) (int, string) {
		t.Helper()
		resp, err := client.Post("http://docker"+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	body := `{"Labels":{"com.docker.compose.project.working_dir":"/Users/a/p"},"HostConfig":{"Binds":["/Users/a/p:/etc/p:rw","/var/run/docker.sock:/var/run/docker.sock","cache:/c"],"Mounts":[{"Type":"bind","Source":"/Users/a/q"},{"Type":"volume","Source":"v"}]}}`
	if code, _ := post("/v1.52/containers/create", body); code != http.StatusCreated || !strings.Contains(created, `"ExtraHosts":["host.docker.internal:host-gateway"]`) || !strings.Contains(created, `"cache:/c"`) {
		t.Errorf("%d, the guest got %q", code, created)
	}
	if !slices.Equal(needed, []string{"/Users/a/p", "/Users/a/q"}) || project != "/Users/a/p" {
		t.Errorf("needs %v of %s", needed, project)
	}
	created, refuse = "", errors.New("no")
	code, answer := post("/v1.52/containers/create", body)
	var m struct{ Message string }
	if json.Unmarshal([]byte(answer), &m); code != http.StatusForbidden || m.Message != "go-workspace: no" || created != "" {
		t.Errorf("%d %s, the guest got %q", code, answer, created)
	}
	if code, _ := post("/v1.52/containers/create", `{"HostConfig":{"Binds":["data:/x"]}}`); code != http.StatusCreated {
		t.Errorf("a container without folders of the Mac: %d", code)
	}
	needed = nil
	if post("/v1.52/containers/old/start", ""); !slices.Equal(needed, []string{"/Users/a/p/x"}) {
		t.Errorf("a start needs %v", needed)
	}

	c, err := dial(t.Context(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "POST /v1.52/containers/old/attach HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	in := bufio.NewReader(c)
	resp, err := http.ReadResponse(in, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatal(resp, err)
	}
	io.WriteString(c, "hello ")
	c.(*net.UnixConn).CloseWrite()
	if all, err := io.ReadAll(in); err != nil || string(all) != "hello bye" {
		t.Errorf("attached: %q %v", all, err)
	}
}

func TestKnowsMac(t *testing.T) {
	const added = `"host.docker.internal:host-gateway"]`
	for body, want := range map[string]string{
		`{"Image":"x"}`:                      `{"HostConfig":{"ExtraHosts":[` + added + `},"Image":"x"}`,
		`{"HostConfig":{"ExtraHosts":null}}`: `{"HostConfig":{"ExtraHosts":[` + added + `}}`,
		`{"HostConfig":{"ExtraHosts":["a:1.2.3.4"],"Memory":9007199254740993}}`: `{"HostConfig":{"ExtraHosts":["a:1.2.3.4",` + added + `,"Memory":9007199254740993}}`,
		`{"HostConfig":{"ExtraHosts":["host.docker.internal:1.2.3.4"]}}`:        "",
		`{"HostConfig":{"NetworkMode":"container:a"}}`:                          "",
		`null`: "", `[`: "",
	} {
		if want == "" {
			want = body
		}
		if got := string(knowsMac([]byte(body))); got != want {
			t.Errorf("%s: %s", body, got)
		}
	}
}

// TestCheckContainers has a Docker that started containers by itself.
func TestCheckContainers(t *testing.T) {
	dir, err := os.MkdirTemp("", "d") // short enough for a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	const state = `"State":{"Restarting":true}`
	specs := map[string]string{
		"loops":   `{"HostConfig":{"Binds":["/Users/me/p:/etc/p"]},"Config":{"Labels":{"com.docker.compose.project.working_dir":"/Users/me/p"}},` + state + `}`,
		"shared":  `{"HostConfig":{"Binds":["/Users/me/q/a:/a"]},` + state + `}`,
		"volume":  `{"HostConfig":{"Binds":["data:/data"]},` + state + `}`,
		"stopped": `{"HostConfig":{"Binds":["/Users/me/s:/s"],"RestartPolicy":{"Name":"always"}},"State":{}}`,
		"failed":  `{"HostConfig":{"Mounts":[{"Type":"bind","Source":"/Users/me/f"}],"RestartPolicy":{"Name":"always"}},"State":{"Error":"no such path"}}`,
		"partly":  `{"HostConfig":{"Binds":["/Users/me/no:/no","/Users/me/t:/t"]},` + state + `}`,
		"refused": `{"HostConfig":{"Binds":["/Users/me/no:/no"]},` + state + `}`,
	}
	var restarted []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("all") == "" {
			t.Error("asked for running containers only")
		}
		list := []map[string]any{}
		for id := range specs {
			list = append(list, map[string]any{"Id": id, "Names": []string{"/" + id}})
		}
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("GET /containers/{id}/json", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, specs[r.PathValue("id")]) })
	mux.HandleFunc("POST /containers/{id}/restart", func(w http.ResponseWriter, r *http.Request) {
		restarted = append(restarted, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	})
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: mux}
	go s.Serve(l)
	defer s.Close()

	d := newDockerDoor(l.Addr().String(), func(_ context.Context, sources []string, project string) error {
		if sources[0] == "/Users/me/no" {
			return errors.New("the user said no")
		}
		if sources[0] == "/Users/me/p" && project != "/Users/me/p" {
			t.Error("project", project)
		}
		return nil
	})
	defer d.close()
	err = d.check(t.Context(), func(path string) bool { return Within(path, "/Users/me/q") })
	if err == nil || strings.Count(err.Error(), "the user said no") != 2 {
		t.Error(err)
	}
	slices.Sort(restarted)
	if want := []string{"failed", "loops", "partly"}; !slices.Equal(restarted, want) {
		t.Errorf("restarted %v, want %v", restarted, want)
	}
}
