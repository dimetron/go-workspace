package workspace

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

const userConfig = `# my clusters
apiVersion: v1
kind: Config
clusters:
    - name: work # do not delete
      cluster:
        server: https://work.example.com
        x-unknown: {a: [1, "2"]}
contexts:
    - name: work
      context: {cluster: work, user: me}
current-context: work
users:
    - name: me
      user: {token: abc}
`

// ownMac gives the test a home folder without the user's own defaults.
func ownMac(t *testing.T) (home string) {
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOCKER_CONFIG", filepath.Join(home, ".docker"))
	t.Setenv("KUBECONFIG", filepath.Join(home, "kube", "config"))
	return home
}

// TestLiveHostDefault uses the Docker and k3s of a workspace with the docker
// and kubectl commands of this Mac, with a home folder of its own.
func TestLiveHostDefault(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install Docker and k3s in a guest")
	}
	home := ownMac(t)
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: filepath.Join(home, "c"),
		File: filepath.Join(home, "workspaces.json"), Passwords: &keychain.Memory{},
		Emit: func(event string, data any) {
			if event == "status" {
				t.Logf("%s %+v", time.Now().Format("15:04:05"), data.(State).Status)
			}
		},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	ctx := t.Context()
	mac := func(name string, args ...string) (string, error) { // as in a terminal
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(name string, args ...string) string {
		t.Helper()
		out, err := mac(name, args...)
		if err != nil {
			t.Fatalf("%s %v: %s", name, args, out)
		}
		return out
	}
	must("docker", "context", "create", "before", "--docker", "host=unix:///nowhere")
	must("docker", "context", "use", "before")
	os.MkdirAll(filepath.Join(home, "kube"), 0o700)
	os.WriteFile(os.Getenv("KUBECONFIG"), []byte(userConfig), 0o600)
	contexts := func() string {
		t.Helper()
		return must("docker", "context", "show") + " " + must("kubectl", "config", "current-context")
	}

	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	if err := w.SetHostDefault(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := contexts(); got != "before work" {
		t.Error("before Docker runs:", got)
	}
	for _, name := range []string{"docker", "k3s"} {
		began := time.Now()
		if err := w.AddOn(ctx, id, name, "start"); err != nil {
			t.Fatal(name, err)
		}
		t.Logf("%s is ready after %v", name, time.Since(began).Round(time.Second))
	}
	if got := contexts(); got != "go-workspace go-workspace" {
		t.Errorf("%s %+v", got, w.HostDefault(ctx))
	}
	t.Log(must("docker", "version", "--format", "client {{.Client.Version}}, server {{.Server.Version}} {{.Server.Os}}"))
	t.Log(must("kubectl", "get", "nodes", "--no-headers"))

	client := &http.Client{Timeout: 3 * time.Second}
	answers := func(what string, port int) bool {
		t.Helper()
		began := time.Now()
		for time.Since(began) < 40*time.Second {
			if r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", port)); err == nil {
				r.Body.Close()
				t.Logf("%s answers on 127.0.0.1:%d after %v: %s", what, port, time.Since(began).Round(time.Millisecond), r.Status)
				return true
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Logf("%s does NOT answer on 127.0.0.1:%d", what, port)
		return false
	}
	build := filepath.Join(home, "build")
	os.Mkdir(build, 0o700)
	os.WriteFile(filepath.Join(build, "Dockerfile"), []byte("FROM busybox:1.37\nCOPY index.html /w/\nCMD [\"httpd\",\"-f\",\"-p\",\"80\",\"-h\",\"/w\"]\n"), 0o600)
	os.WriteFile(filepath.Join(build, "index.html"), []byte("built"), 0o600)
	must("docker", "build", "-q", "-t", "live-web:1", build)
	must("docker", "run", "-d", "--name", "live-web", "-p", "18091:80", "live-web:1")
	if !answers("docker run -p", 18091) {
		t.Error("a published port does not reach the Mac")
	}
	out, err := mac("docker", "run", "--rm", "-v", build+":/x", "busybox:1.37", "ls", "-A", "/x")
	t.Logf("-v of a Mac folder: %q %v", out, err)
	must("docker", "rm", "-f", "live-web")

	os.WriteFile(filepath.Join(home, "k.yaml"), []byte(strings.NewReplacer("18089", "18089, nodePort: 30089", "{name: web}\nspec:\n  selector", "{name: web}\nspec:\n  type: NodePort\n  selector").Replace(testCluster)+`---
apiVersion: v1
kind: Service
metadata: {name: balanced}
spec:
  type: LoadBalancer
  selector: {app: web}
  ports: [{port: 18092, targetPort: 8080, nodePort: 30092}]
`), 0o600)
	must("kubectl", "apply", "-f", filepath.Join(home, "k.yaml"))
	if out, err := mac("kubectl", "rollout", "status", "statefulset/web", "--timeout=90s"); err != nil {
		why, _ := mac("kubectl", "describe", "pod", "web-0")
		all, _ := mac("kubectl", "get", "pods", "-A", "-o", "wide")
		t.Fatalf("%s\n%s\n%s", out, why, all)
	}
	t.Log(must("kubectl", "get", "services", "--no-headers"))
	// gvx does not see the rules that lead to these. If one answers one day,
	// the window should no longer say that they need Forward.
	for what, port := range map[string]int{"NodePort": 30089, "LoadBalancer": 18092} {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
			c.Close()
			t.Error(what, "answers on this Mac")
		}
	}
	if f, err := w.Forward(ctx, id, guest.Port{Kind: "service", Namespace: "default", Name: "balanced", Port: 18092}, 0); err != nil || !answers("LoadBalancer with Forward", f.Local) {
		t.Error(err)
	}

	if err := w.AddOn(ctx, id, "docker", "stop"); err != nil {
		t.Fatal(err)
	}
	if got := contexts(); got != "before go-workspace" {
		t.Error("after Docker has stopped:", got)
	}
	if err := w.SetAutoStart(id, "docker", true); err != nil {
		t.Fatal(err)
	}
	if err := w.SetAutoStart(id, "k3s", true); err != nil {
		t.Fatal(err)
	}
	w.Stop(id)
	if got := contexts(); got != "before work" {
		t.Error("after the workspace has stopped:", got)
	}
	began := time.Now()
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("boot with autostart returns after %v", time.Since(began).Round(time.Millisecond))
	for time.Since(began) < 4*time.Minute && contexts() != "go-workspace go-workspace" {
		time.Sleep(time.Second)
	}
	a, err := w.AddOns(ctx, id)
	if err != nil || contexts() != "go-workspace go-workspace" || slices.ContainsFunc([]string{"docker", "k3s"}, func(n string) bool { return a.State(n).State != "running" || a.Jobs[n].Failed != "" }) {
		t.Fatalf("autostart: %s %s %s %+v %v", contexts(), a.Docker, a.K3s, a.Jobs, err)
	}
	t.Logf("both run %v after the start", time.Since(began).Round(time.Second))
	t.Log(must("kubectl", "get", "nodes", "--no-headers")) // the port is a new one
	if err := w.SetHostDefault(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if got := contexts(); got != "before work" {
		t.Error("after switching it off:", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".kube", "config")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("used another kubeconfig")
	}
}
