package workspace

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-workspace/app/internal/guest"
)

// TestLiveTools checks the programs of the image that no other test uses, and
// that Tailscale keeps its keys, but not in a duplicate. It does not log in.
func TestLiveTools(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, _ := filepath.Abs("../../..")
	dir := t.TempDir()
	w := New(Config{
		Tool:  cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")),
		Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"),
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	sh := func(id, script string) string {
		t.Helper()
		out, err := w.output(t.Context(), id, "sh", "-lc", script)
		if err != nil {
			t.Fatalf("%s: %s %v", script, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	start := func(id string) {
		t.Helper()
		if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
			t.Fatal(err)
		}
	}
	const id, state = FirstWorkspace, "/var/lib/tailscale/tailscaled.state"
	start(id)
	t.Log(sh(id, "claude --version; pi --version; hostname; free -m | sed -n 2p"))
	// An upgrade replaces the pi of the image, and adds no package.
	const upgrade = `old=$(stat -c %i /usr/local/bin/pi); zsh -c "pi upgrade" >/dev/null 2>&1 || echo failed
		[ "$old" != "$(stat -c %i /usr/local/bin/pi)" ] || echo unchanged
		apk info -e pi-go; which -a pi; pi --version | cut -d" " -f1`
	if got := sh(id, upgrade); got != "/usr/local/bin/pi\npi" {
		t.Errorf("pi upgrade: %s", got)
	}
	if got := sh(id, "hostname; pgrep -x tailscaled || echo idle"); got != id+".sandbox\nidle" {
		t.Error(got)
	}
	if got := sh(id, "tailscale status 2>&1; pgrep -x tailscaled || echo idle"); !strings.Contains(got, "Tailscale is off") || !strings.HasSuffix(got, "idle") {
		t.Errorf("not allowed: %s", got)
	}
	// A pod or a container can have a tailscaled too. It is not that of the workspace.
	sh(id, `cp /bin/bash /tmp/tailscaled; setsid /tmp/tailscaled -c "sleep 3600; true" >/dev/null 2>&1 & sleep 1; pgrep -x tailscaled >/dev/null`)
	tailscale := func(want string) {
		t.Helper()
		if got := sh(id, "addon status | jq -r .tailscale.state"); got != want {
			t.Errorf("Tailscale is %s, want %s", got, want)
		}
	}
	tailscale("stopped")
	if err := w.SetAccess(t.Context(), id, "tailscale", true); err != nil {
		t.Fatal(err)
	}
	if got := sh(id, "tailscale status 2>&1 || true"); !strings.Contains(got, "Logged out") {
		t.Errorf("status: %s", got)
	}
	// What Tailscale needs to be an exit node or a subnet router.
	const net = "cd /proc/sys/net; cat ipv4/ip_forward ipv6/conf/all/forwarding ipv4/conf/all/rp_filter | xargs; test -c /dev/net/tun && ip -br link show tailscale0"
	if got := sh(id, net); !strings.HasPrefix(got, "1 1 0\ntailscale0") {
		t.Errorf("network of Tailscale: %s", got)
	}
	tailscale("login")
	if err := w.SetAccess(t.Context(), id, "tailscale", false); err != nil {
		t.Fatal(err)
	}
	tailscale("stopped")
	if got := sh(id, "pgrep -x tailscaled | wc -l"); got != "1" {
		t.Errorf("%s processes are left, want only that of the pod", got)
	}
	if err := w.SetAccess(t.Context(), id, "tailscale", true); err != nil {
		t.Fatal(err)
	}
	// Without a login it has no keys yet: this stands for one.
	sh(id, `tailscale status >/dev/null 2>&1; pkill -x tailscaled; sleep 1; echo '{"kept":"a2VwdA=="}' >`+state)
	other, err := w.Duplicate(id, "Copy")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Stop(id); err != nil {
		t.Fatal(err)
	}
	start(id)
	const up = "for i in $(seq 100); do pgrep -x tailscaled >/dev/null && break; sleep 0.2; done; pgrep -x tailscaled >/dev/null; tailscale status >/dev/null 2>&1; "
	if got := sh(id, up+"cat "+state); !strings.Contains(got, "a2VwdA==") {
		t.Errorf("Tailscale lost its keys with a restart: %s", got)
	}
	if err := w.SetAccess(t.Context(), other.ID, "tailscale", true); err != nil {
		t.Fatal(err)
	}
	start(other.ID)
	if got := sh(other.ID, up+"cat "+state); strings.Contains(got, "kept") {
		t.Errorf("a duplicate has the keys of the first workspace: %s", got)
	}
}
