package workspace

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/internal/netwatch"
	"go-workspace/internal/routing"
)

// TestLivePhone sends traffic of a guest through an iPhone's USB tethering, and
// checks that it leaves through that interface and no other. It needs the built
// tool and image (GO_WORKSPACE_TOOL and GO_WORKSPACE_IMAGE name private copies),
// a tethered iPhone, and a little of its mobile data: well under 100 KB.
func TestLivePhone(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	var mac guest.MacNet
	list, err := mac.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// GO_WORKSPACE_PHONE_IF names another interface in place of the iPhone, to
	// try the mechanics. Then the two paths may share an address.
	standIn := os.Getenv("GO_WORKSPACE_PHONE_IF")
	phone, ok := guest.Chosen(guest.PhoneChoice{On: true, Interface: standIn}, list)
	if !ok {
		t.Skip("no iPhone is tethered by USB")
	}
	var other guest.MacInterface // another interface, to tell the paths apart
	for _, i := range list {
		if i.Name != phone.Name {
			other = i
		}
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	tool, image := filepath.Join(root, "go-workspace"), filepath.Join(root, "linux/image.tar")
	if v := os.Getenv("GO_WORKSPACE_TOOL"); v != "" {
		tool = v
	}
	if v := os.Getenv("GO_WORKSPACE_IMAGE"); v != "" {
		image = v
	}
	dir := t.TempDir()
	w := New(Config{
		Tool: tool, Image: image, Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go w.Follow(ctx)

	const id = FirstWorkspace
	set := func(n guest.Net) {
		t.Helper()
		if err := w.SetNet(id, n); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond) // the plan reaches the guest
	}
	on := guest.PhoneChoice{On: true, Interface: standIn}
	mk := func(choice guest.PhoneChoice, plan routing.Plan, rules ...netwatch.Rule) guest.Net {
		return guest.Net{Config: netwatch.Config{Policy: netwatch.Policy{Rules: rules}}, IPhone: choice, Plan: plan}
	}
	if err := w.SetNet(id, mk(on, routing.Plan{})); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	g, _ := w.Guest(id)
	sh := func(script string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
		defer cancel()
		out, err := g.Command(ctx, g.Current(), "sh", "-c", script).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	// Everything of one destination that the Mac's sockets did, by way and local address.
	seen := func(dst string) map[string]netwatch.Record {
		g.Traffic.Mu.Lock()
		defer g.Traffic.Mu.Unlock()
		out := map[string]netwatch.Record{}
		for _, r := range g.Traffic.Records {
			if r.Address == dst {
				k := r.Via + "|" + r.Local
				old := out[k]
				old.Add(*r)
				old.Via, old.Local = r.Via, r.Local
				out[k] = old
			}
		}
		return out
	}
	var target string // the address that the paths are compared by
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for range 60 {
			if ok() {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("timed out: %s (%+v)", what, seen(target))
	}

	// The link is there, and `wifi phone` gave it its address.
	waitFor("phone0 with its address", func() bool {
		out, _ := sh("ip -4 addr show phone0")
		return strings.Contains(out, routing.PhoneGuest)
	})
	if out, _ := sh("ip -o link show eth0; ip -4 -o addr show eth0"); !strings.Contains(out, "10.0.2.15") {
		t.Errorf("eth0 changed: %s", out)
	}
	st, err := w.PhoneState(t.Context(), id)
	if err != nil || !st.Found || st.Interface != phone.Name || st.Address != phone.Address {
		t.Fatalf("%+v %v", st, err)
	}

	// The address of a public page. Looking it up goes through eth0 and the Mac.
	target, _ = sh("getent ahostsv4 example.com | awk '{print $1; exit}'")
	if _, err := netip.ParseAddr(target); err != nil {
		t.Fatalf("no address for example.com: %q", target)
	}
	const page = `curl -sS -m 90 -o /tmp/page -w '%{http_code}' -H 'Host: example.com' http://` // plus the address
	fetch := func(to string) (string, error) {
		return sh(`rm -f /tmp/page; ` + page + to + `; grep -c "Example Domain" /tmp/page`)
	}

	// 1. eth0 goes out of the Mac's own network.
	if out, err := fetch(target); err != nil && !strings.HasPrefix(out, "200") {
		t.Fatalf("by eth0: %v %s (%+v)", err, out, g.Status())
	}
	waitFor("a report of the eth0 connection", func() bool { return len(seen(target)) > 0 })
	var viaMac netwatch.Record
	for _, r := range seen(target) {
		viaMac = r
	}
	if viaMac.Via != "" || viaMac.Local == "" {
		t.Fatalf("eth0: %+v", viaMac)
	}
	t.Logf("eth0: the Mac's socket used %s", viaMac.Local)
	if viaMac.Local == phone.Address && standIn == "" {
		t.Errorf("eth0 left through the phone: %+v", viaMac)
	}
	if other.Address != "" && viaMac.Local != other.Address {
		t.Logf("note: the socket used %s, and the other interface has %s", viaMac.Local, other.Address)
	}

	// 2. The address goes through the phone, as soon as the plan says so.
	set(mk(on, routing.Plan{Phone: target + "/32"}))
	if out, _ := sh("ip route get " + target); !strings.Contains(out, "phone0") {
		t.Errorf("the route after the change: %s", out)
	}
	if out, err := fetch(target); err != nil && !strings.HasPrefix(out, "200") {
		t.Fatalf("by the phone: %v %s", err, out)
	} else if !strings.HasSuffix(out, "1") {
		t.Errorf("no page in the answer: %s", out)
	}
	waitFor("a report of the phone connection", func() bool { _, ok := seen(target)["phone|"+phone.Address]; return ok })
	for k, r := range seen(target) {
		t.Logf("%s: %d connections, %d sent, %d received", k, r.Allowed, r.Sent, r.Received)
	}
	if r := seen(target)["phone|"+phone.Address]; r.Received == 0 {
		t.Errorf("nothing came back through the phone: %+v", r)
	}

	// 3. A deny rule applies to the phone's traffic.
	set(mk(on, routing.Plan{Phone: target + "/32"}, netwatch.Rule{Host: target + "/32"}))
	before := seen(target)["phone|"+phone.Address]
	if out, err := fetch(target); err == nil {
		t.Errorf("the rule did not stop the connection: %s", out)
	}
	waitFor("a denial", func() bool { return seen(target)["phone|"+phone.Address].Denied > 0 })
	if after := seen(target)["phone|"+phone.Address]; after.Allowed != before.Allowed {
		t.Errorf("a denied connection was opened: %+v then %+v", before, after)
	}

	// 4. Names go through the phone too: the guest asks the gateway of phone0.
	set(mk(on, routing.Plan{Phone: target + "/32"}))
	named := false     // whether a name was answered by the phone's router
	if standIn == "" { // another interface may have no name server
		answer, err := sh("nslookup example.com " + routing.PhoneGateway)
		named = err == nil && strings.Contains(answer, "Address")
		// Some Macs drop port 53 of programs that Apple has not signed, so
		// the answer can be missing. The question must still have left by the phone.
		t.Logf("a name through the phone, answered=%v: %s", named, strings.ReplaceAll(answer, "\n", " | "))
		waitFor("the question in the traffic list", func() bool {
			g.Traffic.Mu.Lock()
			defer g.Traffic.Mu.Unlock()
			for _, r := range g.Traffic.Records {
				if r.Via == "phone" && r.Port == 53 && r.Local == phone.Address {
					return true
				}
			}
			return false
		})
	}
	// A denied name gets a placeholder, as on the other path.
	set(mk(on, routing.Plan{}, netwatch.Rule{Host: "example.com"}))
	if out, _ := sh("nslookup example.com " + routing.PhoneGateway); !strings.Contains(out, "198.18.") {
		t.Errorf("a denied name was answered: %s", out)
	}

	// 5. A route change applies live, in both directions, and the rest can be the phone.
	set(mk(on, routing.Plan{Phone: target + "/32"}))
	set(mk(on, routing.Plan{}))
	if out, _ := sh("ip route get " + target); strings.Contains(out, "phone0") {
		t.Errorf("the route stayed: %s", out)
	}
	set(mk(on, routing.Plan{Rest: routing.Phone}))
	if out, _ := sh("ip route get 198.51.100.1; cat /etc/resolv.conf"); !strings.Contains(out, "dev phone0") || !strings.Contains(out, "nameserver "+routing.PhoneGateway) {
		t.Errorf("the rest through the phone: %s", out)
	}
	if out, _ := sh("ip route get 10.0.2.3; ip -4 -o addr show eth0"); !strings.Contains(out, "dev eth0") || !strings.Contains(out, "10.0.2.15") {
		t.Errorf("eth0 after the change: %s", out)
	}
	if named {
		// By name, with the system's resolver, and nothing else changed.
		if out, err := sh(`curl -sS -m 90 -o /dev/null -w '%{http_code}' http://example.com`); err != nil || out != "200" {
			t.Errorf("a page by name through the phone: %v %s", err, out)
		}
		waitFor("the connection of the name", func() bool {
			g.Traffic.Mu.Lock()
			defer g.Traffic.Mu.Unlock()
			for _, r := range g.Traffic.Records {
				if r.Host == "example.com" && r.Via == "phone" && r.Local == phone.Address {
					return true
				}
			}
			return false
		})

	}
	// 6. Without the interface nothing leaves, and nothing takes its place.
	set(mk(guest.PhoneChoice{On: true, Interface: "en98"}, routing.Plan{Phone: target + "/32"}))
	waitFor("the missing interface", func() bool { st, _ := w.PhoneState(t.Context(), id); return !st.Found })
	time.Sleep(3 * time.Second) // the app tells the guest about it
	macBefore := seen(target)
	start := time.Now()
	if out, err := sh(`curl -sS -m 20 -o /dev/null -w '%{http_code}' http://` + target); err == nil {
		t.Errorf("connected without the interface: %s", out)
	}
	t.Logf("the refusal took %v", time.Since(start).Round(time.Millisecond))
	time.Sleep(1500 * time.Millisecond)
	after := seen(target)
	for k, r := range after {
		if old, had := macBefore[k]; !had || r.Allowed != old.Allowed || r.Sent != old.Sent {
			t.Errorf("the Mac opened a connection (%s): %+v", k, r)
		}
	}
	if out, err := sh("nslookup example.com " + routing.PhoneGateway); err == nil && !strings.Contains(out, "can't") && strings.Contains(out, "Address 1") {
		t.Errorf("a name was answered without the interface: %s", out)
	}
	// And with the switch off, nothing leads to the phone.
	set(mk(guest.PhoneChoice{}, routing.Plan{Phone: target + "/32"}))
	if out, _ := sh("ip route get " + target); strings.Contains(out, "phone0") {
		t.Errorf("a route to a switched-off phone: %s", out)
	}
}
