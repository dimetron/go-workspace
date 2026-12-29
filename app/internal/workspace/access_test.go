package workspace

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

func TestAccess(t *testing.T) {
	dir := t.TempDir()
	c := Config{Cache: dir, File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{}}
	load := func() *Workspaces {
		t.Helper()
		w := New(c)
		if err := w.Load(); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := load()
	if a := *w.List()[0].Access; a != (Access{}) {
		t.Errorf("the first workspace: %+v", a)
	}
	s, err := w.Create("New")
	if err != nil || *s.Access != (Access{}) {
		t.Errorf("a new workspace: %+v %v", s.Access, err)
	}
	if err := w.SetAccess(t.Context(), s.ID, "k3s", true); err != nil {
		t.Fatal(err)
	}
	if err := w.SetAccess(t.Context(), s.ID, "registry", true); err == nil {
		t.Error("accepted another service")
	}
	if *s.Access != (Access{}) {
		t.Error("changed a copy")
	}
	d, err := w.copySettings(s.ID, FirstWorkspace)
	if err != nil || *d.Access != (Access{}) {
		t.Errorf("a duplicate: %+v %v", d.Access, err)
	}
	l := load().List()
	if *l[0].Access != (Access{}) || *l[1].Access != (Access{K3s: true}) {
		t.Errorf("loaded: %+v %+v", l[0].Access, l[1].Access)
	}

	// A list from before there was a choice.
	b, _ := os.ReadFile(c.File)
	old := regexp.MustCompile(`(?s)"access": \{[^}]*\},?`).ReplaceAllString(string(b), "")
	if strings.Contains(old, "tailscale") {
		t.Fatal(old)
	}
	os.WriteFile(c.File, []byte(old), 0o600)
	for _, s := range load().List() {
		if *s.Access != (Access{Docker: true, K3s: true, Tailscale: true}) {
			t.Errorf("%s from an older version: %+v", s.ID, s.Access)
		}
	}
}

// TestLiveAccess starts Docker and k3s, which it downloads.
func TestLiveAccess(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to boot a guest")
	}
	root, _ := filepath.Abs("../../..")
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
	taken := func() bool { // by a program or workspace of the user
		c, err := net.DialTimeout("tcp", "127.0.0.1:6443", time.Second)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	busy := taken()
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker", "k3s"} {
		if err := w.AddOn(ctx, id, name, "start"); err != nil {
			t.Fatal(name, err)
		}
	}
	allow := func(service string, on bool) {
		t.Helper()
		if err := w.SetAccess(ctx, id, service, on); err != nil {
			t.Fatal(service, on, err)
		}
	}
	docker := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", g.DockerSocket())
	}}}
	version := func() int {
		t.Helper()
		r, err := docker.Get("http://docker/version")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	kube := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	server := ""
	cluster := func() error {
		r, err := kube.Get(server + "/version") // any answer will do
		if err == nil {
			r.Body.Close()
		}
		return err
	}

	if got := version(); got != http.StatusForbidden {
		t.Errorf("Docker answers %d in a new workspace", got)
	}
	if _, err := os.Stat(g.Kubeconfig()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a new workspace has a kubeconfig: %v", err)
	}
	if !busy && taken() {
		t.Error("the API of k3s is open on port 6443")
	}
	if out, err := w.output(ctx, id, "sh", "-c", "docker version >/dev/null && kubectl get nodes -o name"); err != nil {
		t.Errorf("inside: %s %v", out, err)
	}

	allow("docker", true)
	allow("k3s", true)
	if got := version(); got != http.StatusOK {
		t.Errorf("Docker answers %d", got)
	}
	helper, err := exec.Command("lsof", "-nP", "-a", "-iTCP", "-sTCP:LISTEN", "-p", strconv.Itoa(g.Current().Pid)).CombinedOutput()
	if open := regexp.MustCompile(`:(6443|6444|102\d\d) `).FindAllString(string(helper), -1); open != nil {
		t.Errorf("ports of k3s are open on this computer: %v %v", open, err)
	}
	b, err := os.ReadFile(g.Kubeconfig())
	if err != nil {
		t.Fatal(err)
	}
	server = regexp.MustCompile(`https://127\.0\.0\.1:\d+`).FindString(string(b))
	if err := cluster(); err != nil {
		t.Errorf("k3s: %v", err)
	}
	events, err := docker.Get("http://docker/events")
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	cut := make(chan struct{})
	go func() { io.Copy(io.Discard, events.Body); close(cut) }()

	allow("docker", false)
	allow("k3s", false)
	select {
	case <-cut:
	case <-time.After(5 * time.Second):
		t.Error("a connection to Docker outlived the access")
	}
	if got := version(); got != http.StatusForbidden {
		t.Errorf("Docker answers %d after that", got)
	}
	if cluster() == nil {
		t.Error("k3s answers after that")
	}
	if _, err := os.Stat(g.Kubeconfig()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the kubeconfig is still there: %v", err)
	}
	time.Sleep(time.Second) // gvx looks for new ports five times a second
	if !busy && taken() {
		t.Error("the API of k3s is open on port 6443 after that")
	}
}
