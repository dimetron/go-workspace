package workspace

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

func TestCheckDockerConfig(t *testing.T) {
	for text, want := range map[string]string{
		"": "", " \n": "", "{}": "", ` {"debug": true} `: "", `{"features": {"cdi": true}}`: "",
		"[]": "JSON object", "null": "JSON object", "1": "JSON object", `{"a": 1} {}`: "one JSON object",
		"{\n\"debug\": tru\n}": "line 2", `{"debug": true`: "not complete",
		`{"hosts": []}`: `"hosts"`, `{"data-root": "/x"}`: `"data-root"`, `{"containerd-namespace": "x"}`: "k3s",
		`{"features": {"containerd-snapshotter": false}}`: "containerd-snapshotter",
	} {
		got, err := checkDockerConfig(text)
		if want == "" && (err != nil || got != strings.TrimSpace(text)) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %q %v", text, got, err)
		}
	}
}

// TestLiveDockerConfig changes the configuration of a running Docker.
func TestLiveDockerConfig(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install Docker in a guest")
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
	const debug = "{\n  \"debug\": true,\n  \"registry-mirrors\": [\"https://mirror.example.com\"]\n}"
	if err := w.SetDockerConfig(ctx, id, debug); err != nil { // before the first start
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	if err := w.AddOn(ctx, id, "docker", "start"); err != nil {
		t.Fatal(err)
	}
	info := func() string {
		t.Helper()
		out, err := w.output(ctx, id, "docker", "info", "--format", "{{.Debug}} {{.RegistryConfig.Mirrors}}")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := info(); got != "true [https://mirror.example.com/]" {
		t.Error("before the first start:", got)
	}
	if out, err := w.output(ctx, id, "stat", "-c", "%a", daemonFile); strings.TrimSpace(string(out)) != "600" {
		t.Errorf("mode %s %v", out, err)
	}
	if err := w.SetDockerConfig(ctx, id, `{"debug": false}`); err != nil {
		t.Fatal(err)
	}
	if got := info(); got != "false []" {
		t.Error("after a change:", got)
	}
	for _, bad := range []string{`{"no-such-option": 1}`, `{"debug": "yes"}`, `{"hosts": ["tcp://0.0.0.0:2375"]}`} {
		err := w.SetDockerConfig(ctx, id, bad)
		t.Logf("%s: %v", bad, err)
		if err == nil || w.dockerConfig(id).Text != `{"debug": false}` || info() != "false []" {
			t.Errorf("%s: saved, or Docker is not as before", bad)
		}
	}
	// It passes the check of dockerd, but keeps it from starting.
	const broken = `{"bridge": "no-such-bridge"}`
	err = w.SetDockerConfig(ctx, id, broken)
	t.Logf("%s: %v", broken, err)
	c, _ := w.DockerConfig(id)
	if err == nil || c.Text != broken || c.Worked != `{"debug": false}` || !c.Known {
		t.Errorf("%+v", c)
	}
	if err := w.RestoreDockerConfig(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := info(); got != "false []" {
		t.Error("after going back:", got)
	}
	if err := w.SetDockerConfig(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if out, err := w.output(ctx, id, "sh", "-c", "test ! -e "+daemonFile); err != nil {
		t.Errorf("the file is still there: %s", out)
	}
}
