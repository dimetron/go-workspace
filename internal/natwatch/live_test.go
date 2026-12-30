package natwatch

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go-workspace/internal/netwatch"
)

// TestLive runs programs in a guest and checks what gets through and what is
// reported. It needs the built tool and image, and the internet.
func TestLive(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	tool, socket := cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), filepath.Join(t.TempDir(), "s")
	policies, send, _ := os.Pipe()
	receive, reports, _ := os.Pipe()
	set := func(p netwatch.Policy) {
		if err := json.NewEncoder(send).Encode(netwatch.Config{Policy: p, Names: []netwatch.Name{{Name: "fixed.test", Address: "1.1.1.1"}}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	set(netwatch.Policy{})
	guest := exec.Command(tool, "run", "-i", "--pull=never", "--watch-network", "--cache-dir", t.TempDir(),
		"--control-socket", socket, filepath.Join(root, "linux/image.tar"), "cat")
	guest.ExtraFiles = []*os.File{policies, reports}
	guest.Stderr = os.Stderr
	stdin, _ := guest.StdinPipe()
	if err := guest.Start(); err != nil {
		t.Fatal(err)
	}
	policies.Close()
	reports.Close()
	defer guest.Wait()
	defer stdin.Close()

	var mu sync.Mutex
	seen := map[netwatch.Key]*netwatch.Record{}
	go func() {
		for lines := bufio.NewScanner(receive); lines.Scan(); {
			var rs []netwatch.Record
			if err := json.Unmarshal(lines.Bytes(), &rs); err != nil {
				t.Error(err)
			}
			mu.Lock()
			for _, r := range rs {
				t.Logf("%+v", r)
				if old := seen[r.Key()]; old != nil {
					old.Add(r)
				} else {
					seen[r.Key()] = &r
				}
			}
			mu.Unlock()
		}
	}()
	sh := func(script string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, tool, "exec", "-S", socket, "--", "sh", "-c", script).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	for start := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		if out, err := sh("true <" + DevicePath); err == nil {
			break
		} else if time.Since(start) > time.Minute {
			t.Fatal(out, err)
		}
	}
	expect := func(what, script string, works bool) {
		t.Helper()
		start := time.Now()
		out, err := sh(script)
		if (err == nil) != works {
			t.Errorf("%s: %v %s", what, err, out)
		}
		t.Logf("%s: %v, %v", what, err, time.Since(start).Round(time.Millisecond))
	}
	has := func(app, host string, denied bool) {
		t.Helper()
		for range 30 {
			mu.Lock()
			for k, r := range seen {
				if strings.HasSuffix(k.App, app) && k.Host == host && (denied && r.Denied > 0 || !denied && r.Allowed > 0 && r.Received > 0) {
					mu.Unlock()
					return
				}
			}
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("no report of %s to %s, denied %v", app, host, denied)
	}
	const curl, wget = "curl -sS -m 10 -o /dev/null ", "wget -q -T 10 -O /dev/null "
	curlPath, _ := sh("readlink -f $(command -v curl)")

	expect("curl, open", curl+"https://example.com", true)
	has(curlPath, "example.com", false)
	expect("wget, open", wget+"http://example.org", true)
	has("wget", "example.org", false)

	// What is told about a process must be about the file that it runs.
	evidence := func(app, host string) netwatch.Process {
		t.Helper()
		has(app, host, false)
		mu.Lock()
		defer mu.Unlock()
		for k, r := range seen {
			if strings.HasSuffix(k.App, app) && k.Host == host && len(r.Processes) > 0 {
				return r.Processes[len(r.Processes)-1]
			}
		}
		t.Errorf("no process of %s to %s", app, host)
		return netwatch.Process{}
	}
	sum := func(file string) string { out, _ := sh("sha256sum " + file); return strings.Fields(out + " -")[0] }
	p := evidence(curlPath, "example.com")
	if want := sum(curlPath); p.File.SHA256 != want || p.File.Problem != "" || p.File.Size == 0 || p.PID == 0 || p.UID != 0 ||
		time.Since(p.Started).Abs() > time.Minute || !strings.HasSuffix(p.Command, "/dev/null https://example.com") {
		t.Errorf("curl is %s, but: %+v", want, p)
	}
	expect("a copy with other content that is gone", "cp "+curlPath+" /tmp/copy; echo more >>/tmp/copy; sha256sum /tmp/copy >/tmp/sum; "+
		"su nobody -s /bin/sh -c '/tmp/copy -sS -m 10 -o /dev/null -H \"Authorization: Bearer s3cret\" https://www.example.org & sleep .05; wait'", true)
	want, _ := sh("cut -d' ' -f1 /tmp/sum")
	if p = evidence("/tmp/copy", "www.example.org"); p.File.SHA256 != want || p.UID != 65534 || len(p.Parents) == 0 || strings.Contains(p.Command, "s3cret") {
		t.Errorf("the copy is %s, but: %+v", want, p)
	}
	expect("replaced while it runs", `cp `+curlPath+` /tmp/swap; sha256sum /tmp/swap >/tmp/sum
		(sleep 1; printf 'GET / HTTP/1.0\r\nHost: example.net\r\n\r\n'; sleep 1) | /tmp/swap -sS -m 10 -o /dev/null telnet://example.net:80 &
		sleep .3; rm /tmp/swap; echo other >/tmp/swap; wait $!`, true)
	want, _ = sh("cut -d' ' -f1 /tmp/sum")
	if p = evidence("/tmp/swap", "example.net"); p.File.SHA256 != want {
		t.Errorf("swap was %s, but: %+v", want, p)
	}

	// Finding a connection's program must not trip over programs that exit.
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	expect("while programs exit", `
		for i in $(seq 12); do (while [ ! -e /tmp/done ]; do for j in 1 2 3 4 5 6 7 8; do sleep 0 & done; wait; done) & done
		seq 300 | xargs -P 8 -I{} curl -sS -m 10 -o /dev/null http://10.0.2.2:`+port+`; r=$?
		touch /tmp/done; wait; exit $r`, true)

	// A UDP socket that is not connected, as Tailscale has: here, and behind the
	// NAT of a network namespace, as in a pod.
	socat, _ := sh("readlink -f $(command -v socat)")
	udp := func(what, before, prefix string, rules []netwatch.Rule, arrives bool) {
		t.Helper()
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		port := c.LocalAddr().(*net.UDPAddr).Port
		set(netwatch.Policy{Rules: rules})
		expect(what, before+fmt.Sprintf("(for i in 1 2 3; do echo hello; sleep 1; done) | %s socat -t1 - UDP4-DATAGRAM:10.0.2.2:%d", prefix, port), true)
		c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		if _, _, err := c.ReadFrom(make([]byte, 16)); (err == nil) != arrives {
			t.Errorf("%s: arrived %v, want %v", what, err == nil, arrives)
		}
		mu.Lock()
		defer mu.Unlock()
		for k, r := range seen {
			if k.Protocol == "udp" && int(k.Port) == port && (k.App != socat || (r.Denied > 0) == arrives) {
				t.Errorf("%s: %+v", what, r)
			}
		}
	}
	pod := `ip netns add pod; ip link add v0 type veth peer name v1 netns pod; ip addr add 10.42.0.1/24 dev v0; ip link set v0 up
		ip -n pod addr add 10.42.0.2/24 dev v1; ip -n pod link set v1 up; ip -n pod route add default via 10.42.0.1
		sysctl -qw net.ipv4.ip_forward=1; iptables -t nat -A POSTROUTING -s 10.42.0.0/24 ! -o v0 -j MASQUERADE; `
	udp("unconnected UDP", "", "", nil, true)
	udp("unconnected UDP in a pod", pod, "ip netns exec pod", nil, true)
	udp("denied unconnected UDP", "", "", []netwatch.Rule{{App: socat}}, false)
	udp("denied unconnected UDP in a pod", "", "ip netns exec pod", []netwatch.Rule{{App: socat}}, false)
	set(netwatch.Policy{})

	// A VPN connects while the guest runs: its DNS server knows one domain.
	company, _ := dnsServer(t, map[string]string{"wiki.corp.example.": "192.0.2.77"})
	const wiki = ` | grep -q '^192.0.2.77 '`
	expect("company name before the VPN", "getent ahostsv4 wiki.corp.example"+wiki, false)
	vpn := netwatch.HostDNS{Search: []string{"corp.example"}, Domains: []netwatch.DomainDNS{{Domain: "corp.example", Servers: []string{company}}}}
	if err := json.NewEncoder(send).Encode(netwatch.Config{Host: vpn}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	expect("company name with the VPN", "getent ahostsv4 wiki.corp.example"+wiki, true)
	expect("short name with the VPN", "getent ahostsv4 wiki"+wiki, true)
	expect("other names with the VPN", curl+"https://example.com", true)
	set(netwatch.Policy{})
	expect("company name after the VPN", "getent ahostsv4 wiki.corp.example"+wiki, false)

	expect("fixed name", `[ "$(getent ahostsv4 fixed.test | awk '{print $1; exit}')" = 1.1.1.1 ]`, true)
	set(netwatch.Policy{Rules: []netwatch.Rule{{Host: "example.com"}}})
	expect("denied name", curl+"https://www.example.com", false)
	has(curlPath, "www.example.com", true)
	expect("another name", curl+"https://example.org", true)
	expect("denied name at a known address", `a=$(getent hosts example.org | awk '{print $1; exit}'); `+curl+`--resolve example.com:443:$a https://example.com`, false)
	has(curlPath, "example.com", true)

	set(netwatch.Policy{Rules: []netwatch.Rule{{App: curlPath}}})
	expect("denied program", curl+"https://example.org", false)
	expect("another program", wget+"http://example.org", true)

	set(netwatch.Policy{Deny: true, Rules: []netwatch.Rule{{App: curlPath, Host: "example.org", Allow: true}}})
	expect("allowed pair", curl+"https://example.org", true)
	expect("same host, other program", wget+"http://example.org", false)
	expect("same program, other host", curl+"https://example.com", false)
	expect("bare address", curl+"-k https://1.1.1.1", false)
	has(curlPath, "fixed.test", true) // its pinned name
	expect("another DNS server", "nslookup example.com 1.1.1.1", false)
	expect("the Mac", curl+"http://10.0.2.2:9", false)
}
