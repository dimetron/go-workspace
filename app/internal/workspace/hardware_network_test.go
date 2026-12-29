package workspace

import (
	"context"
	"encoding/json"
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

// TestHardwareNetwork checks the network settings on the WiFi link. It needs
// the same as TestHardware.
func TestHardwareNetwork(t *testing.T) {
	ssid, password := os.Getenv("GO_WORKSPACE_SSID"), os.Getenv("GO_WORKSPACE_PASSWORD")
	if ssid == "" {
		t.Skip("set GO_WORKSPACE_SSID and GO_WORKSPACE_PASSWORD, and plug the adapter in")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	events, dir := make(chan guest.WiFi, 1000), t.TempDir()
	w := New(Config{
		Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
		Emit: func(_ string, e any) {
			if s, ok := e.(State); ok && s.WiFi != nil {
				events <- *s.WiFi
			}
		},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	if err := w.Start(id, guest.Settings{Adapter: true, Network: "open"}); err != nil {
		t.Fatal(err)
	}
	sh := func(script string) (string, bool) {
		out, err := w.output(t.Context(), id, "sh", "-c", script)
		return strings.TrimSpace(string(out)), err == nil
	}
	set := func(n guest.Net) {
		t.Helper()
		if err := w.SetNet(id, n); err != nil {
			t.Fatal(err)
		}
		time.Sleep(700 * time.Millisecond)
	}

	joinWiFi(t, w, events, ssid, password)

	const fetch = "curl -sS -m 15 -o /dev/null https://"
	through := func(ip string) string {
		s, _ := sh("ip route get " + ip + " | grep -o 'dev [a-z0-9]*'")
		return strings.TrimPrefix(s, "dev ")
	}
	if got := through("1.1.1.1"); got != "wlan0" {
		t.Errorf("the default is %s", got)
	}
	speed, _ := sh("curl -s -m 20 -o /dev/null -w '%{speed_download}' 'https://speed.cloudflare.com/__down?bytes=50000000'")
	t.Logf("download: %s bytes/s", speed)
	speed, _ = sh("head -c 20000000 /dev/zero | curl -s -m 20 -o /dev/null -w '%{speed_upload}' --data-binary @- https://speed.cloudflare.com/__up")
	t.Logf("upload: %s bytes/s", speed)
	pings, _ := sh("ping -c 20 -i 0.2 -q $(ip route | sed -n 's/^default via \\([0-9.]*\\).*/\\1/p') | tail -2")
	t.Logf("access point: %s", pings)
	if out, ok := sh(fetch + "example.com"); !ok {
		t.Error("an allowed connection failed:", out)
	}

	// Rules, by name and for one program. The other program goes on.
	set(guest.Net{Config: netwatch.Config{Policy: netwatch.Policy{Rules: []netwatch.Rule{{App: "/usr/bin/curl", Host: "example.com"}, {Host: "example.net"}}}}})
	for script, want := range map[string]bool{
		fetch + "example.com":                           false,
		fetch + "www.example.net":                       false,
		fetch + "example.org":                           true,
		"wget -q -T 10 -O /dev/null http://example.com": true,
	} {
		started := time.Now()
		if _, ok := sh(script); ok != want {
			t.Errorf("%s: %v", script, ok)
		}
		t.Logf("%s: %v", script, time.Since(started).Round(time.Millisecond))
	}

	// Only listed subnets use WiFi, and a name is pinned.
	set(guest.Net{Config: netwatch.Config{Names: []netwatch.Name{{Name: "pinned.test", Address: "1.1.1.1"}}},
		Plan: routing.Plan{Rest: routing.Mac, WiFi: "1.0.0.0/8 -x 1.0.0.0/24"}})
	for ip, want := range map[string]string{"1.1.1.1": "wlan0", "1.0.0.1": "eth0", "9.9.9.9": "eth0"} {
		if got := through(ip); got != want {
			t.Errorf("%s goes through %s", ip, got)
		}
	}
	for _, script := range []string{fetch + "1.1.1.1", fetch + "example.org"} {
		if out, ok := sh(script); !ok {
			t.Error(script, out)
		}
	}
	if a, err := w.Resolve(t.Context(), id, "pinned.test"); err != nil || len(a) != 1 || a[0] != (guest.Address{Address: "1.1.1.1", Interface: "wlan0"}) {
		t.Errorf("%v %v", a, err)
	}
	set(guest.Net{Config: netwatch.Config{Names: []netwatch.Name{{Name: "pinned.test", Address: "1.1.1.1"}}}})
	if a, err := w.Resolve(t.Context(), id, "pinned.test"); err != nil || len(a) != 1 || a[0].Address != "1.1.1.1" {
		t.Errorf("over WiFi: %v %v", a, err)
	}
	time.Sleep(1500 * time.Millisecond)
	traffic, _ := w.Traffic(id)
	for _, p := range traffic.Programs {
		for _, h := range p.Hosts {
			t.Logf("%s %s %v allowed %d denied %d sent %d received %d", p.App, h.Host, h.Ports, h.Allowed, h.Denied, h.Sent, h.Received)
		}
	}
	w.Disconnect(id)
	if got := through("1.1.1.1"); got != "eth0" {
		t.Errorf("after leaving, the default is %s", got)
	}
}

// joinWiFi connects the first workspace to a network with a password.
func joinWiFi(t *testing.T, w *Workspaces, events chan guest.WiFi, ssid, password string) {
	t.Helper()
	const id = FirstWorkspace
	raw, err := w.Scan(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var found []struct {
		SSID, BSSID string
		Channel     int
	}
	json.Unmarshal(raw, &found)
	j := guest.Join{SSID: ssid, Password: password, Secured: true}
	for _, n := range found {
		if n.SSID == ssid && j.BSSID == "" {
			j.BSSID, j.Channel = n.BSSID, n.Channel
		}
	}
	if j.BSSID == "" {
		t.Fatalf("the network was not heard among %d", len(found))
	}
	started := time.Now()
	if err := w.Connect(id, j); err != nil {
		t.Fatal(err)
	}
	for state, link := "", ""; state != "connected"; {
		select {
		case e := <-events:
			if e.Link != link {
				link = e.Link
				t.Log(link)
			}
			if state = e.State; state == "off" && e.Error != "" {
				t.Fatal(e.Error)
			}
			if state == "connected" && (e.Internet != "yes" || e.Problem != "") {
				t.Errorf("internet %q, problem %q", e.Internet, e.Problem)
			}
		case <-time.After(time.Minute):
			t.Fatal("no connection")
		}
	}
	t.Logf("connected in %v", time.Since(started).Round(time.Millisecond))
}

// TestHardwareWiFiAndPhone uses WiFi, the iPhone and the Mac at the same time in
// one workspace. It needs what TestHardware needs, and a tethered iPhone. It
// uses a few KB of mobile data.
func TestHardwareWiFiAndPhone(t *testing.T) {
	ssid, password := os.Getenv("GO_WORKSPACE_SSID"), os.Getenv("GO_WORKSPACE_PASSWORD")
	if ssid == "" {
		t.Skip("set GO_WORKSPACE_SSID and GO_WORKSPACE_PASSWORD, and plug the adapter and the iPhone in")
	}
	var mac guest.MacNet
	list, err := mac.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := guest.Chosen(guest.PhoneChoice{On: true}, list); !ok {
		t.Skip("no iPhone is tethered by USB")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	events, dir := make(chan guest.WiFi, 1000), t.TempDir()
	w := New(Config{
		Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
		Emit: func(_ string, e any) {
			if s, ok := e.(State); ok && s.WiFi != nil {
				select {
				case events <- *s.WiFi:
				default:
				}
			}
		},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go w.Follow(ctx)
	const id = FirstWorkspace
	// Three addresses of one service that says where a request comes from.
	const onWiFi, onPhone, onMac = "1.1.1.1", "1.0.0.1", "104.16.124.96"
	if err := w.SetNet(id, guest.Net{IPhone: guest.PhoneChoice{On: true}, Plan: routing.Plan{Rest: routing.WiFi, Phone: onPhone + "/32", Mac: onMac + "/32"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Adapter: true, Network: "open"}); err != nil {
		t.Fatal(err)
	}
	joinWiFi(t, w, events, ssid, password)
	time.Sleep(3 * time.Second)
	sh := func(script string) string {
		out, _ := w.output(t.Context(), id, "sh", "-c", script)
		return strings.TrimSpace(string(out))
	}
	through := func(ip string) string { return sh("ip route get " + ip + " | grep -o 'dev [a-z0-9]*' | cut -c5-") }
	from := func(ip string) string {
		where := "https://" + ip
		if ip == onMac { // it needs the name
			where = "--resolve www.cloudflare.com:443:" + ip + " https://www.cloudflare.com"
		}
		return sh("curl -sk -m 40 " + where + "/cdn-cgi/trace | sed -n 's/^ip=//p'")
	}
	want := map[string]string{onWiFi: "wlan0", onPhone: "phone0", onMac: "eth0"}
	for ip, dev := range want {
		if got := through(ip); got != dev {
			t.Errorf("%s goes through %q, not %s", ip, got, dev)
		}
	}
	// All at once.
	type answer struct {
		ip, from string
		took     time.Duration
	}
	answers, seen := make(chan answer), map[string]string{}
	for ip := range want {
		go func() {
			started := time.Now()
			answers <- answer{ip, from(ip), time.Since(started)}
		}()
	}
	for range want {
		a := <-answers
		seen[a.ip] = a.from
		t.Logf("%s: answered %v in %v", want[a.ip], a.from != "", a.took.Round(time.Millisecond))
		if a.from == "" {
			t.Errorf("nothing came back through %s", want[a.ip])
		}
	}
	// The addresses themselves stay out of the log.
	t.Logf("WiFi and iPhone leave from different public addresses: %v; WiFi and Mac from the same: %v",
		seen[onWiFi] != seen[onPhone], seen[onWiFi] == seen[onMac])
	if seen[onPhone] != "" && seen[onPhone] == seen[onWiFi] {
		t.Error("the iPhone's traffic left where WiFi's did")
	}

	// Without WiFi, the iPhone goes on.
	w.Disconnect(id)
	time.Sleep(3 * time.Second)
	if got := through(onPhone); got != "phone0" {
		t.Errorf("after leaving WiFi, %s goes through %q", onPhone, got)
	}
	if from(onPhone) == "" {
		t.Error("after leaving WiFi, nothing came back through the iPhone")
	}
}
