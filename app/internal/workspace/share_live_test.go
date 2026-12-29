package workspace

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/hostdefault"
	"go-workspace/app/internal/keychain"
)

const composeFile = `services:
  gateway:
    image: cr.agentgateway.dev/agentgateway:v1.7.0
    command: [-f, /etc/agentgateway/config.yaml]
    ports: ["127.0.0.1:4081:4000"]
    volumes: [".:/etc/agentgateway"]
    extra_hosts: ["host.docker.internal:host-gateway"]
  web:
    image: busybox:1.37
    user: "65532:65532"
    working_dir: /src
    command: sh -c 'id -u > data/uid && exec httpd -f -p 8080 -h /src'
    ports: ["127.0.0.1:4080:8080"]
    volumes: [".:/src", "./data:/src/data"]
`

const gatewayConfig = `binds:
- port: 4000
  listeners:
  - routes:
    - policies:
        directResponse: {status: 200, body: "answered by the gateway"}
`

// TestLiveCompose runs docker compose up in a folder of the Mac, as a user
// does. It needs what TestLiveSharedImages needs, and free ports 4080 and 4081.
func TestLiveCompose(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install Docker in a guest")
	}
	docker, err := hostdefault.DockerProgram()
	if err != nil {
		t.Skip(err)
	}
	root, _ := filepath.Abs("../../..")
	project, err := os.MkdirTemp(root, "compose-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(project)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Mkdir(filepath.Join(project, "data"), 0o755)
	write("compose.yaml", composeFile)
	write("config.yaml", gatewayConfig)
	write("page", "one")

	dir := t.TempDir()
	asked, yes := []string{}, false
	w := New(Config{
		Tool:  cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")),
		Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	w.Ask = func(_, folder string) bool { asked = append(asked, folder); return yes }
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	g, err := w.Guest(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SetAccess(t.Context(), id, "docker", true); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	if err := w.AddOn(t.Context(), id, "docker", "start"); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), docker, append([]string{"-H", "unix://" + g.DockerSocket()}, args...)...)
		cmd.Dir, cmd.Stdin = project, strings.NewReader("typed")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("docker %v: %v\n%s", args, err, out)
		}
		return out
	}
	get := func(url, want string) {
		t.Helper()
		var got string
		for range 40 {
			if resp, err := http.Get(url); err != nil {
				got = err.Error()
			} else {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if got = string(b); strings.Contains(got, want) {
					return
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Errorf("%s: %q, want %q\n%s", url, got, want, must("compose", "logs", "--tail", "20"))
	}

	if out, err := run("compose", "up", "-d"); err == nil || !strings.Contains(out, "may not use") {
		t.Errorf("without a permission: %v\n%s", err, out)
	}
	yes, w.asking.refused = true, nil
	began := time.Now()
	must("compose", "up", "-d")
	t.Log("compose up:", time.Since(began).Round(100*time.Millisecond))
	if len(asked) != 2 || asked[1] != project {
		t.Errorf("asked for %v", asked)
	}
	get("http://localhost:4081/", "answered by the gateway")
	get("http://localhost:4080/page", "one")
	get("http://localhost:4080/data/uid", "65532") // written by an ordinary user
	write("page", "two")
	get("http://localhost:4080/page", "two")
	if b, err := os.ReadFile(filepath.Join(project, "data/uid")); err != nil || string(b) != "65532\n" {
		t.Errorf("on the Mac: %q %v", b, err)
	}
	if out := must("run", "--rm", "-i", "busybox:1.37", "cat"); !strings.Contains(out, "typed") {
		t.Errorf("run -i: %q", out)
	}
	if out := must("compose", "exec", "-T", "web", "cat", "/etc/hosts"); !strings.Contains(out, "10.0.2.2\thost.docker.internal") {
		t.Errorf("the Mac has another address:\n%s", out)
	}

	// After a restart the folder is there before Docker starts the containers.
	if err := w.Stop(id); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	if err := w.AddOn(t.Context(), id, "docker", "start"); err != nil {
		t.Fatal(err)
	}
	must("compose", "up", "-d")
	get("http://localhost:4081/", "answered by the gateway")
	get("http://localhost:4080/page", "two")
	if err := w.Unshare(t.Context(), id, project); err != nil {
		t.Error(err)
	}
	get("http://localhost:4080/page", "404") // running containers lose it at once
	must("compose", "down")
}

const volumesFile = `services:
  loops:
    image: busybox:1.37
    restart: unless-stopped
    command: sh -c 'cat /conf/page && exec httpd -f -p 4000 -h /conf'
    ports: ["127.0.0.1:%d:4000"]
    volumes: [".:/conf"]
  shared-db:
    image: postgres:18-alpine
    restart: unless-stopped
    environment: {POSTGRES_PASSWORD: test, PGDATA: /db/data}
    volumes: ["./db:/db", "./init.sql:/docker-entrypoint-initdb.d/init.sql:ro"]
  volume-db:
    image: postgres:18-alpine
    restart: unless-stopped
    environment: {POSTGRES_PASSWORD: test, PGDATA: /db/data}
    volumes: ["db:/db"]
volumes: {db: {}}
`

// TestLiveVolumes checks that containers which Docker starts by itself get
// their folders, that databases keep their data in folders and volumes, and
// that localhost answers. Set GO_WORKSPACE_TAKEN to a port that `tailscale
// serve` has, to check that as well.
func TestLiveVolumes(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install Docker in a guest")
	}
	docker, err := hostdefault.DockerProgram()
	if err != nil {
		t.Skip(err)
	}
	root, _ := filepath.Abs("../../..")
	project, err := os.MkdirTemp(root, "compose-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(project)
	port := cmp.Or(os.Getenv("GO_WORKSPACE_TAKEN"), "4082")
	number, _ := strconv.Atoi(port)
	for name, text := range map[string]string{
		"compose.yaml": fmt.Sprintf(volumesFile, number), "page": "from the Mac",
		"init.sql": "create table t (n int); insert into t values (41);",
	} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	w := New(Config{
		Tool:  cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")),
		Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	w.Ask = func(string, string) bool { return true }
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	g, err := w.Guest(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SetAccess(t.Context(), id, "docker", true); err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
			t.Fatal(err)
		}
		if err := w.AddOn(t.Context(), id, "docker", "start"); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), docker, append([]string{"-H", "unix://" + g.DockerSocket(), "compose"}, args...)...)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		if err != nil {
			return err.Error() + ": " + string(out)
		}
		return strings.TrimSpace(string(out))
	}
	eventually := func(what, want string, get func() string) {
		t.Helper()
		began, got := time.Now(), ""
		for time.Since(began) < 90*time.Second {
			if got = get(); strings.Contains(got, want) {
				t.Logf("%s: after %v", what, time.Since(began).Round(100*time.Millisecond))
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Errorf("%s: %q, want %q\n%s", what, got, want, run("logs", "--tail", "15"))
	}
	page := func() string {
		resp, err := http.Get("http://localhost:" + port + "/page")
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	query := func(service, sql string) func() string {
		return func() string {
			return run("exec", "-T", service, "psql", "-h", "127.0.0.1", "-U", "postgres", "-tAc", sql)
		}
	}

	start()
	if out := run("up", "-d"); strings.Contains(out, "exit status") {
		t.Fatal(out)
	}
	eventually("page", "from the Mac", page)
	eventually("database in a folder", "41", query("shared-db", "select n from t"))
	eventually("database in a volume", "1", query("volume-db", "create table if not exists t (n int); insert into t values (1); select n from t"))
	query("shared-db", "insert into t values (42)")()

	// The workspace forgets the folder, as if an older version had made the
	// containers. Docker then starts them by itself.
	if err := w.Stop(id); err != nil {
		t.Fatal(err)
	}
	if err := w.Unshare(t.Context(), id, project); err != nil {
		t.Fatal(err)
	}
	start()
	eventually("page without a share", "from the Mac", page)
	eventually("data in a folder", "42", query("shared-db", "select max(n) from t"))
	eventually("data in a volume", "1", query("volume-db", "select n from t"))
	if list, _ := w.Shares(id); len(list) != 1 || list[0].Path != project {
		t.Errorf("shares: %v", list)
	}
	run("down", "-v")
	if port != "4082" {
		eventually("port is free again", "refused", page)
	}
}
