package hostdefault

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const k3sAccess = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: Q0E=
    server: https://127.0.0.1:5001
  name: default
contexts:
- context:
    cluster: default
    user: default
  name: default
current-context: default
kind: Config
users:
- name: default
  user:
    client-key-data: S0VZ
`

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

func TestKubeDefault(t *testing.T) {
	home := ownMac(t)
	config, access := os.Getenv("KUBECONFIG"), filepath.Join(home, "k3s.yaml")
	os.WriteFile(access, []byte(k3sAccess), 0o600)
	read := func() string {
		b, _ := os.ReadFile(config)
		return string(b)
	}
	h := &Lender{file: filepath.Join(home, "state.json"), Workspace: "main"}

	for _, before := range []string{"", "apiVersion: v1\nkind: Config\n", "clusters: []\ncontexts: null\n", userConfig} {
		os.RemoveAll(filepath.Dir(config))
		if before != "" {
			os.MkdirAll(filepath.Dir(config), 0o700)
			os.WriteFile(config, []byte(before), 0o644)
		}
		if err := h.lendKube(access); err != nil {
			t.Fatal(err)
		}
		c, err := readKube(config)
		if err != nil || c.current() != contextName || !c.has(contextName) || !strings.Contains(read(), "https://127.0.0.1:5001") {
			t.Fatalf("after %q: %s %v", before, read(), err)
		}
		if s, _ := os.Stat(config); s.Mode().Perm() != 0o600 {
			t.Error("mode", s.Mode())
		}
		if b, _ := os.ReadFile(config + ".go-workspace-backup"); string(b) != before {
			t.Errorf("backup: %q", b)
		}
		h.endKube()
		if h.Kube != nil || h.kubeProblem != "" || strings.Contains(read(), contextName) || strings.Contains(read(), "S0VZ") {
			t.Errorf("not undone: %s %s", h.kubeProblem, read())
		}
	}
	for _, kept := range []string{"# my clusters", "# do not delete", `x-unknown: {a: [1, "2"]}`, "current-context: work", "token: abc"} {
		if !strings.Contains(read(), kept) {
			t.Errorf("lost %q: %s", kept, read())
		}
	}

	// The user has chosen another context in the meantime.
	if err := h.lendKube(access); err != nil {
		t.Fatal(err)
	}
	changeKube(config, func(c *kubeFile) error { c.use("work2"); return nil })
	h.endKube()
	if c, _ := readKube(config); c.current() != "work2" || c.has(contextName) {
		t.Errorf("%s", read())
	}

	// A crash: the next run of the app puts things right.
	changeKube(config, func(c *kubeFile) error { c.use("work"); return nil })
	if err := h.lendKube(access); err != nil {
		t.Fatal(err)
	}
	next := &Lender{}
	if err := next.Load(h.file, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if c, _ := readKube(config); c.current() != "work" || c.has(contextName) || next.Workspace != "main" || next.Kube != nil {
		t.Errorf("after a crash: %+v %s", next, read())
	}

	// What it must not change.
	for _, bad := range []string{"a: 1\n---\nb: 2\n", "- a\n", "a: [\n", "clusters: {a: b}\n"} {
		os.WriteFile(config, []byte(bad), 0o600)
		if err := h.lendKube(access); err == nil || read() != bad {
			t.Errorf("%q became %q: %v", bad, read(), err)
		}
	}
	os.WriteFile(config, []byte(userConfig), 0o600)
	os.WriteFile(config+".lock", nil, 0o600)
	if err := h.lendKube(access); err == nil || read() != userConfig {
		t.Error("ignored the lock of kubectl")
	}
	t.Setenv("KUBECONFIG", "/a:/b")
	if err := h.lendKube(access); err == nil {
		t.Error("chose one of two files")
	}
}

// TestDockerDefault needs the docker command, but no Docker.
func TestDockerDefault(t *testing.T) {
	home := ownMac(t)
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip(err)
	}
	ctx := t.Context()
	docker := func(args ...string) string {
		t.Helper()
		out, err := dockerCLI(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Setenv("DOCKER_HOST", "unix:///nowhere") // must not matter
	docker("context", "create", "other", "--docker", "host=unix:///other.sock")
	docker("context", "use", "other")
	h := &Lender{file: filepath.Join(home, "state.json"), Workspace: "main"}
	lend := func() {
		t.Helper()
		if err := h.lendDocker(ctx, "unix:///ours.sock"); err != nil {
			t.Fatal(err)
		}
		if got := docker("context", "inspect", "--format", "{{.Name}} {{.Endpoints.docker.Host}}"); got != contextName+" unix:///ours.sock" {
			t.Error(got)
		}
	}
	ended := func(want string) {
		t.Helper()
		h.endDocker()
		if got := docker("context", "show"); got != want || h.Docker != nil || h.dockerProblem != "" {
			t.Errorf("%s, not %s. %s", got, want, h.dockerProblem)
		}
		if strings.Contains(docker("context", "ls"), contextName) {
			t.Error("our context is still there")
		}
	}
	lend()
	if s := h.State(ctx); !s.Docker.Ours || s.Docker.Previous != "other" || s.Kube.Ours {
		t.Errorf("%+v", s)
	}
	ended("other")
	lend()
	docker("context", "use", "default") // the user's choice stays
	ended("default")
	docker("context", "use", "other")
	lend()
	docker("context", "rm", "other")
	ended("default")
	lend()
	docker("context", "use", "default")
	docker("context", "rm", contextName) // the user was faster
	ended("default")
}
