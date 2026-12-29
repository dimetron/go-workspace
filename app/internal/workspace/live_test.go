package workspace

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/internal/netwatch"
	"go-workspace/internal/routing"
)

// TestLiveNetwork checks the network settings and the list of traffic in a
// real workspace.
func TestLiveNetwork(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	events := make(chan string, 1000)
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{}, Emit: func(e string, _ any) { events <- e },
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	if err := w.SetNet(id, guest.Net{Config: netwatch.Config{Names: []netwatch.Name{{Name: "Pinned.test", Address: "203.0.113.9"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if i, err := w.Interfaces(ctx, id); err != nil || !strings.Contains(string(i.Links), "eth0") || !strings.Contains(string(i.Routes), "10.0.2.2") || !slices.Equal(i.DNS, []string{"10.0.2.3"}) {
		t.Errorf("%s %s %v %v", i.Links, i.Routes, i.DNS, err)
	}
	if a, err := w.Resolve(ctx, id, "pinned.test"); err != nil || !slices.Equal(a, []guest.Address{{Address: "203.0.113.9", Interface: "eth0"}}) {
		t.Errorf("%v %v", a, err)
	}
	for _, bad := range []string{"no-such-name.invalid", "$(reboot)", "-x"} {
		if a, err := w.Resolve(ctx, id, bad); err == nil {
			t.Errorf("%s: %v", bad, a)
		}
	}
	fetch := func() error {
		_, err := w.output(ctx, id, "curl", "-sS", "-m", "15", "-o", "/dev/null", "https://example.com")
		return err
	}
	if err := fetch(); err != nil {
		t.Fatal(err)
	}
	if err := w.SetNet(id, guest.Net{Config: netwatch.Config{Policy: netwatch.Policy{Rules: []netwatch.Rule{{App: "/usr/bin/curl", Host: "example.com"}}}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := fetch(); err == nil {
		t.Error("the rule had no effect")
	}
	time.Sleep(1500 * time.Millisecond)
	traffic, _ := w.Traffic(id)
	if p := traffic.Programs; len(p) != 1 || p[0].App != "/usr/bin/curl" || len(p[0].Hosts) != 1 || p[0].Rule || !p[0].Allow {
		t.Errorf("%+v", p)
	} else if h := p[0].Hosts[0]; h.Host != "example.com" || h.Allowed < 1 || h.Denied < 1 || h.Received == 0 || h.Allow || !h.Rule {
		t.Errorf("%+v", h)
	}
	if !slices.Contains(slices.Collect(func(yield func(string) bool) {
		for len(events) > 0 && yield(<-events) {
		}
	}), "traffic") {
		t.Error("no event about traffic")
	}
	if err := w.SetNet(id, guest.Net{Plan: routing.Plan{Mac: "nonsense"}}); err == nil {
		t.Error("accepted a bad list")
	}
}
