package workspace

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

func TestAutoStart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workspaces.json")
	w := New(Config{File: file})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	if w.SetAutoStart(FirstWorkspace, "other", true) == nil || w.SetAutoStart("none", "docker", true) == nil {
		t.Error("accepted an unknown add-on or workspace")
	}
	for _, name := range []string{"k3s", "docker", "registry"} {
		if err := w.SetAutoStart(FirstWorkspace, name, true); err != nil {
			t.Fatal(err)
		}
	}
	w = New(Config{File: file})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	if got := w.autoStart(FirstWorkspace); !slices.Equal(got, []string{"registry", "docker", "k3s"}) {
		t.Error(got)
	}
}

// TestLiveRegistry pushes an image and runs it as a pod.
func TestLiveRegistry(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install a registry, Docker and k3s in a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	ctx := t.Context()
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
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
			t.Fatalf("%s: %s %v", script, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	images := func() string {
		t.Helper()
		a, err := w.AddOns(ctx, id)
		var r struct {
			State  string
			Images []struct {
				Name string
				Tags []string
			}
		}
		if json.Unmarshal(a.Registry, &r); err != nil || r.State != "running" {
			t.Fatalf("%s %v", a.Registry, err)
		}
		var l []string
		for _, i := range r.Images {
			for _, tag := range i.Tags {
				l = append(l, i.Name+":"+tag)
			}
		}
		slices.Sort(l)
		return strings.Join(l, " ")
	}
	for _, name := range guest.AddOnNames {
		act(name, "start")
	}
	shell(`mkdir -p /tmp/b && cd /tmp/b && printf 'FROM busybox:1.37\nCMD ["sleep","1000"]\n' >Dockerfile && docker build -q -t app . &&
		for t in 1.0 latest; do docker tag app localhost:5000/app:$t && docker push -q localhost:5000/app:$t; done`)
	if got := images(); got != "app:1.0 app:latest" {
		t.Error(got)
	}
	shell(`kubectl run app --image localhost:5000/app:1.0 --image-pull-policy Always && kubectl wait --for=condition=Ready pod/app --timeout=15s`)
	t.Log(shell(`kubectl get events --field-selector involvedObject.name=app,reason=Pulled -o jsonpath='{.items[*].message}'`))
	if err := w.DeleteImage(ctx, id, "app:latest"); err != nil {
		t.Error(err)
	}
	if got := images(); got != "app:1.0" {
		t.Errorf("after deleting a tag: %q", got)
	}
	act("k3s", "remove")
	act("docker", "remove")
	if got := images(); got != "app:1.0" {
		t.Errorf("after removing Docker and k3s: %q", got)
	}
	if err := w.SetAutoStart(id, "registry", true); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	for range 60 {
		if a, err := w.AddOns(ctx, id); err == nil && a.State("registry").State == "running" && !a.Jobs["registry"].Busy {
			break
		}
		time.Sleep(time.Second)
	}
	if got := images(); got != "app:1.0" {
		t.Errorf("after a restart: %q", got)
	}
	act("registry", "remove")
	act("registry", "start")
	if got := images(); got != "" {
		t.Errorf("after removing the registry: %q", got)
	}
}
