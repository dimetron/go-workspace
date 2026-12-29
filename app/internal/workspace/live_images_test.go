package workspace

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/hostdefault"
	"go-workspace/app/internal/keychain"
)

// TestLiveSharedImages checks that Docker and k3s use the same images, that
// each works without the other, and that the registry outlives both. It needs
// the built tool, an image with the present guest/addon, Docker's program on
// the Mac, and the internet.
func TestLiveSharedImages(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install Docker, k3s and a registry in a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	docker, err := hostdefault.DockerProgram()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	w := New(Config{
		Tool:  cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")),
		Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	ctx := t.Context()
	g, err := w.Guest(id)
	if err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
			t.Fatal(err)
		}
	}
	act := func(name, action string) {
		t.Helper()
		began := time.Now()
		if err := w.AddOn(ctx, id, name, action); err != nil {
			t.Fatal(name, action, err)
		}
		t.Logf("%s %s: %v", name, action, time.Since(began).Round(time.Second))
	}
	shell := func(script string) string {
		t.Helper()
		out, err := w.output(ctx, id, "bash", "-euc", script)
		if err != nil {
			t.Fatalf("%s: %s %v\n%+v", script, out, err, g.Status())
		}
		return strings.TrimSpace(string(out))
	}
	pod := func(name, image, policy string) {
		t.Helper()
		shell("kubectl run " + name + " --image=" + image + " --image-pull-policy=" + policy +
			" && kubectl wait --for=condition=Ready pod/" + name + " --timeout=60s")
	}

	if err := w.SetAccess(ctx, id, "docker", true); err != nil {
		t.Fatal(err)
	}
	start()
	// mac runs Docker's program on the Mac against the socket of the guest,
	// with settings of its own.
	config, source := t.TempDir(), t.TempDir()
	mac := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, docker, args...)
		cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+config, "DOCKER_CONTEXT=", "DOCKER_HOST=unix://"+g.DockerSocket())
		out, err := cmd.CombinedOutput()
		if err != nil {
			log, _ := w.output(ctx, id, "tail", "-n", "5", "/var/log/docker.log")
			t.Fatalf("docker %v: %s %v\n%s\n%+v", args, out, err, log, g.Status())
		}
		return strings.TrimSpace(string(out))
	}
	file := "FROM busybox:1.37\nRUN echo from the Mac >/built\nCMD [\"sleep\",\"9999\"]\n"
	if err := os.WriteFile(filepath.Join(source, "Dockerfile"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}

	// k3s first, then Docker. A build on the Mac runs as a pod at once.
	act("k3s", "start")
	act("docker", "start")
	mac("build", "-q", "-t", "myapp:dev", source)
	pod("never", "myapp:dev", "Never")
	pod("present", "myapp:dev", "IfNotPresent")
	if got := shell("kubectl exec never -- cat /built"); got != "from the Mac" {
		t.Error(got)
	}
	if got := mac("images", "--format", "{{.Repository}}"); !strings.Contains(got, "rancher/mirrored-pause") {
		t.Errorf("Docker does not show the images of k3s: %s", got)
	}
	if got := mac("ps", "-aq"); got != "" {
		t.Errorf("Docker lists pods as containers: %s", got)
	}

	if got := shell("hostname; kubectl get nodes -o name"); got != id+".sandbox\nnode/gvx" {
		t.Errorf("names: %s", got)
	}

	// Both know the Mac, also when another DNS server took over, as Tailscale does.
	shell("cp /etc/resolv.conf /tmp/resolv.conf; echo nameserver 1.1.1.1 >/etc/resolv.conf; kubectl -n kube-system rollout restart deploy/coredns; kubectl -n kube-system rollout status deploy/coredns --timeout=90s")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello from the Mac") }))
	defer server.Close()
	ask := []string{"wget", "-T5", "-qO-", strings.Replace(server.URL, "127.0.0.1", "host.docker.internal", 1)}
	if got := mac(append([]string{"run", "--rm", "myapp:dev"}, ask...)...); got != "hello from the Mac" {
		t.Errorf("a container: %s", got)
	}
	if got := shell("for i in $(seq 30); do kubectl exec never -- " + strings.Join(ask, " ") + " 2>/dev/null && break; sleep 2; done"); got != "hello from the Mac" {
		t.Errorf("a pod: %s", got)
	}
	shell("cat /tmp/resolv.conf >/etc/resolv.conf")

	// Stopping one leaves the other alone.
	mac("run", "-d", "--name", "web", "-p", "8088:80", "myapp:dev", "sh", "-c", "echo hello >/tmp/index.html; httpd -f -h /tmp")
	act("k3s", "stop")
	if got := shell("curl -fsS --retry 5 --retry-connrefused 127.0.0.1:8088"); got != "hello" {
		t.Error(got)
	}
	act("k3s", "start")
	act("docker", "stop")
	pod("alone", "myapp:dev", "Never")
	act("docker", "start")

	// The registry outlives both, with everything that they have.
	act("registry", "start")
	mac("tag", "myapp:dev", "localhost:5000/myapp:1")
	mac("push", "-q", "localhost:5000/myapp:1")
	act("docker", "remove")
	pod("without-docker", "localhost:5000/myapp:1", "Always")
	act("k3s", "remove")
	if got := shell("ls -A /var/lib/docker /var/lib/rancher | grep -v : || true"); got != "" {
		t.Errorf("left after removing both: %s", got)
	}
	if err := w.Stop(id); err != nil {
		t.Fatal(err)
	}
	start()
	act("registry", "start")
	act("k3s", "start")
	pod("again", "localhost:5000/myapp:1", "Always")
	act("docker", "start")
	if got := mac("run", "--rm", "localhost:5000/myapp:1", "cat", "/built"); got != "from the Mac" {
		t.Error(got)
	}
	// Without k3s, Docker still pulls from it.
	act("k3s", "remove")
	mac("rmi", "-f", "localhost:5000/myapp:1")
	if got := mac("run", "--rm", "--pull=always", "-q", "localhost:5000/myapp:1", "cat", "/built"); got != "from the Mac" {
		t.Error(got)
	}
}
