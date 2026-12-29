package workspace

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

func TestResetReason(t *testing.T) {
	const from = "v1.35.3+k3s2"
	for to, keeps := range map[string]bool{
		"v1.35.3+k3s2": true, "v1.35.4+k3s1": true, "v1.35.3+k3s3": true, "v1.36.0+k3s1": true,
		"v1.35.3+k3s1": false, "v1.35.2+k3s9": false, "v1.34.9+k3s1": false, "v1.37.0+k3s1": false, "v2.35.3+k3s2": false,
	} {
		if reason, err := resetReason(from, to); err != nil || (reason == "") != keeps {
			t.Errorf("%s: %q %v", to, reason, err)
		}
	}
	for _, bad := range []string{"", "1.35.3+k3s1", "v1.35.3", "v1.35.3-rc1+k3s1", "v1.35.3+k3s1;x", "v1.35.3+k3s1\n", "--help", "v1.35.3+k3s1/../x"} {
		if _, err := resetReason(from, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if reason, _ := resetReason("unknown", "v1.35.3+k3s1"); reason == "" {
		t.Error("keeps a cluster of an unknown version")
	}
}

func TestVersions(t *testing.T) {
	answer := `{"data":[{"name":"stable","latest":"v1.36.2+k3s1"},{"name":"latest","latest":"v1.37.1+k3s1"},{"name":"testing","latest":"v1.38.0-rc1+k3s1"},{"name":"none"},
	{"name":"v1.29","latest":"v1.29.9+k3s1"},{"name":"v1.30","latest":"v1.30.9+k3s1"},{"name":"v1.31","latest":"v1.31.9+k3s1"},{"name":"v1.36","latest":"v1.36.2+k3s1"},{"name":"v1.37","latest":"v1.37.1+k3s1"}]}`
	asked := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked++; w.Write([]byte(answer)) }))
	c, file := channelCache{url: s.URL}, filepath.Join(t.TempDir(), "new", "channels.json")
	for range 2 {
		l, err := c.get(t.Context(), file)
		if err != nil || len(l) != 7 {
			t.Fatalf("%v %v", l, err)
		}
	}
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	s.Close()
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(file, old, old)
	l, err := c.get(t.Context(), file)
	if err == nil || len(l) != 7 {
		t.Errorf("offline: %v %v", l, err)
	}
	var got []string
	for _, v := range chooseVersions(l, "v1.29.1+k3s1") {
		got = append(got, v.Version)
		if keeps := v.Version[:5] == "v1.29" || v.Version[:5] == "v1.30"; keeps != (v.Reset == "") {
			t.Errorf("%+v", v)
		}
	}
	want := []string{"v1.37.1+k3s1", "v1.36.2+k3s1", "v1.30.9+k3s1", "v1.29.9+k3s1", "v1.29.1+k3s1"}
	if len(got) != len(want) || got[0] != want[0] || got[4] != want[4] {
		t.Errorf("got %v, want %v", got, want)
	}
	if offline := chooseVersions(nil, "v1.29.1+k3s1"); len(offline) != 1 || offline[0].Reset != "" {
		t.Errorf("%+v", offline)
	}
}

// TestLiveK3sVersion upgrades a cluster, and replaces it by an older one.
func TestLiveK3sVersion(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to download k3s into a guest")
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
	boot := func() {
		t.Helper()
		if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
			t.Fatal(err)
		}
	}
	boot()
	runs := func(version string) {
		t.Helper()
		// Substrate wants this of every node.
		if got, err := w.output(ctx, id, "cat", "/proc/sys/net/ipv4/conf/all/proxy_arp"); err != nil || strings.TrimSpace(string(got)) != "1" {
			t.Errorf("proxy_arp: %s %v", got, err)
		}
		a, err := w.AddOns(ctx, id)
		var node struct{ Nodes []struct{ Version string } }
		json.Unmarshal(a.K3s, &node)
		if s := a.State("k3s"); err != nil || s != (guest.AddOnState{State: "running", Version: version}) || len(node.Nodes) != 1 || node.Nodes[0].Version != version {
			t.Fatalf("want %s: %s %v", version, a.K3s, err)
		}
	}
	change := func(version string, reset bool) error {
		began := time.Now()
		err := w.SetK3sVersion(ctx, id, version, reset)
		t.Logf("%s after %v: %v", version, time.Since(began).Round(time.Second), err)
		return err
	}
	kept := func() bool {
		_, err := w.output(ctx, id, "kubectl", "get", "configmap", "mine")
		return err == nil
	}

	v, err := w.K3sVersions(ctx, id)
	if err != nil || v.Installed != "" || v.Problem != "" || len(v.Versions) < 4 {
		t.Fatalf("%+v %v", v, err)
	}
	t.Logf("%+v", v.Versions)
	const first, patch, next, older = "v1.35.11+k3s1", "v1.35.12+k3s1", "v1.36.8+k3s1", "v1.34.13+k3s1"
	if err := change(first, false); err != nil {
		t.Fatal(err)
	}
	runs(first)
	if _, err := w.output(ctx, id, "kubectl", "create", "configmap", "mine"); err != nil {
		t.Fatal(err)
	}
	// Programs that only know the usual place, such as k9s, find the cluster.
	if out, err := w.output(ctx, id, "kubectl", "--kubeconfig", "/root/.kube/config", "get", "configmap", "mine"); err != nil {
		t.Errorf("%s %v", out, err)
	}
	if err := change("v1.35.99+k3s1", false); err == nil {
		t.Error("installed a release that does not exist")
	}
	runs(first)
	for _, bad := range []string{older, "v1.37.4+k3s1"} {
		if err := change(bad, false); err == nil {
			t.Error("did not ask before deleting the cluster")
		}
	}
	for _, good := range []string{patch, next} {
		if err := change(good, false); err != nil {
			t.Fatal(err)
		}
		if runs(good); !kept() {
			t.Error(good, "lost the data of the cluster")
		}
	}
	w.Stop(id)
	boot()
	if a, err := w.AddOns(ctx, id); err != nil || a.State("k3s") != (guest.AddOnState{State: "stopped", Version: next}) {
		t.Errorf("after a restart: %s %v", a.K3s, err)
	}
	if err := w.AddOn(ctx, id, "k3s", "start"); err != nil {
		t.Fatal(err)
	}
	if runs(next); !kept() {
		t.Error("a restart lost the data")
	}
	if err := change("v1.34.99+k3s1", true); err == nil {
		t.Error("installed a release that does not exist")
	}
	if runs(next); !kept() {
		t.Error("a failed download cost the cluster")
	}
	if err := change(older, true); err != nil {
		t.Fatal(err)
	}
	if runs(older); kept() {
		t.Error("the old cluster is still there")
	}
	if err := w.AddOn(ctx, id, "k3s", "remove"); err != nil {
		t.Fatal(err)
	}
	if err := w.AddOn(ctx, id, "k3s", "start"); err != nil {
		t.Fatal(err)
	}
	a, _ := w.AddOns(ctx, id)
	t.Logf("without a choice: %s", a.State("k3s").Version)
	if a.State("k3s").Version == older {
		t.Error("remembers the version of a k3s that was removed")
	}
}
