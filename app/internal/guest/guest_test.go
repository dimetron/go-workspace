package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/internal/routing"
)

func TestRunArgs(t *testing.T) {
	g := New(Config{Image: "image.tar", Cache: "cache"}, Net{Plan: routing.Plan{Mac: "192.168.1.0/24, 203.0.113.5"}})
	for _, c := range []struct {
		s    Settings
		want string
		not  string
	}{
		{Settings{Network: "local"}, "--local-subnet=192.168.1.0/24", ""},
		{Settings{Network: "internet"}, "--net=nat,isolate-lan", ""},
		{Settings{Network: "none"}, "--net=none", "--auto-publish-addr"},
		{Settings{Network: "open"}, "--auto-publish-addr", ""},
		{Settings{Network: "internet"}, PublishAddr, ""},
	} {
		args, err := g.runArgs(c.s, &Process{dir: "d"})
		if err != nil || !slices.Contains(args, c.want) || slices.Contains(args, c.not) {
			t.Errorf("%+v: %v %v", c.s, args, err)
		}
		if got := args[len(args)-4:]; !slices.Equal(got, append([]string{"image.tar"}, firstProcess...)) {
			t.Errorf("%+v ends in %v", c.s, got)
		}
	}
	g.net = Net{}
	for _, s := range []Settings{{Network: "local"}, {Network: ""}, {Network: "bridge"}} {
		if args, err := g.runArgs(s, &Process{dir: "d"}); err == nil {
			t.Errorf("%+v accepted as %v", s, args)
		}
	}
}

func TestExplain(t *testing.T) {
	for in, want := range map[string]string{
		"":                                      "The guest stopped.",
		"rungvx: platform=hvf\n":                "The guest stopped.",
		"go-workspace-guest: listen unix: no\n": "listen unix: no",
		"rungvx: platform=hvf\nfirst\nrungvx run: something broke\n\n":                    "rungvx run: something broke",
		"rungvx run: something broke\nStopping watchdog\nWatchdog stopped\n":              "rungvx run: something broke",
		"rungvx: platform=hvf\nEXEC: []string{\"cat\"}\nStarting watchdog, period: 45s\n": "The guest stopped.",
	} {
		if got := Explain(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestTail(t *testing.T) {
	w := &Tail{Max: 5}
	for _, s := range []string{"abc", "defg", strings.Repeat("x", 9) + "end"} {
		w.Write([]byte(s))
	}
	if w.String() != "xxend" {
		t.Errorf("%q", w.String())
	}
}

func TestRenameVolumes(t *testing.T) {
	dir := t.TempDir()
	put := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("go-wifi-home.ext4", "home")
	put("go-wifi-docker.ext4", "old docker")
	put("go-workspace-docker.ext4", "docker") // must not be replaced
	for range 2 {
		if err := renameVolumes(dir); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"go-workspace-home.ext4": "home", "go-workspace-docker.ext4": "docker", "go-wifi-docker.ext4": "old docker"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "go-wifi-home.ext4")); err == nil {
		t.Error("the old name is still there")
	}
}

func TestMacKubeconfig(t *testing.T) {
	got := string(macKubeconfig([]byte("    server: https://127.0.0.1:6443\n"), 5001))
	if got != "    server: https://127.0.0.1:5001\n" {
		t.Error(got)
	}
}

func TestAddOnRejects(t *testing.T) {
	g := New(Config{}, Net{})
	for _, c := range [][2]string{{"docker", "container"}, {"status", ""}, {"podman", "start"}} {
		if err := g.AddOn(t.Context(), c[0], c[1]); err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Errorf("%v: %v", c, err)
		}
	}
}

// TestProxyStartsOnDemand checks that the proxy runs only after somebody asked
// for it, once, and again after it ended.
func TestProxyStartsOnDemand(t *testing.T) {
	started := make(chan *exec.Cmd, 10)
	p := &Process{dir: t.TempDir()}
	p.runProxy = func() (*exec.Cmd, error) {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		started <- cmd
		return cmd, nil
	}
	for range 2 {
		if err := p.needProxy(); err != nil {
			t.Fatal(err)
		}
	}
	if len(started) != 1 {
		t.Fatalf("started %d times, want 1", len(started))
	}
	(<-started).Process.Kill()
	for deadline := time.Now().Add(5 * time.Second); len(started) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		p.needProxy()
	}
	if len(started) != 1 {
		t.Fatal("it did not start again")
	}
	(<-started).Process.Kill()
}
