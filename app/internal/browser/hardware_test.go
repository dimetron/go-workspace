package browser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

// typist is a terminal in which someone types a script.
type typist struct {
	ctx context.Context
	in  chan []byte
	out chan []byte
}

func (c *typist) Context() context.Context { return c.ctx }

func (c *typist) Send(b []byte) error { c.out <- b; return nil }

func (c *typist) Receive() ([]byte, error) {
	select {
	case b := <-c.in:
		return b, nil
	case <-c.ctx.Done():
		return nil, io.EOF
	}
}

// TestHardware boots the guest and joins the network GO_WORKSPACE_SSID with
// GO_WORKSPACE_PASSWORD through the USB adapter.
func TestHardware(t *testing.T) {
	ssid, password := os.Getenv("GO_WORKSPACE_SSID"), os.Getenv("GO_WORKSPACE_PASSWORD")
	if ssid == "" {
		t.Skip("set GO_WORKSPACE_SSID and GO_WORKSPACE_PASSWORD, and plug the adapter in")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan guest.WiFi, 100)
	store := &keychain.Memory{}
	g := guest.New(guest.Config{
		Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"), Cache: filepath.Join(root, "linux/cache"), Folder: filepath.Join(root, "linux/cache"),
		Passwords: store, WiFiChanged: func(w guest.WiFi) { events <- w },
	}, guest.Net{})
	if err := g.Start(guest.Settings{Adapter: true, Network: "open"}); err != nil {
		t.Fatal(err)
	}
	defer g.Stop()
	run := func(script string) string {
		out, err := g.Command(t.Context(), g.Current(), "sh", "-c", script).CombinedOutput()
		if err != nil {
			t.Logf("%s: %v", script, err)
		}
		return strings.TrimSpace(string(out))
	}

	term := &typist{t.Context(), make(chan []byte, 3), make(chan []byte, 100)}
	size := binary.BigEndian.AppendUint16([]byte{guest.FrameResize, 0, 99}, 31)
	term.in <- size
	go func() {
		time.Sleep(time.Second)
		term.in <- []byte("\x00stty size; echo $BASH_VERSION; exit\n")
	}()
	if err := g.Terminal(term, "/root"); err != nil {
		t.Fatal(err)
	}
	close(term.out)
	var screen strings.Builder
	for b := range term.out {
		screen.Write(b)
	}
	if !strings.Contains(screen.String(), "31 99") || !strings.Contains(screen.String(), "5.3") {
		t.Errorf("terminal shows %q", screen.String())
	}

	raw, err := g.Scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var found []struct {
		SSID, BSSID, Security string
		Channel               int
	}
	json.Unmarshal(raw, &found)
	j := guest.Join{SSID: ssid, Password: password, Secured: true, Remember: true}
	for _, n := range found {
		if n.SSID == ssid && j.BSSID == "" {
			j.BSSID, j.Channel = n.BSSID, n.Channel
		}
	}
	if j.BSSID == "" {
		t.Fatalf("%s was not heard", ssid)
	}
	until := func(state string) guest.WiFi {
		t.Helper()
		for {
			select {
			case w := <-events:
				t.Logf("%+v", w)
				if w.State == state {
					return w
				}
				if w.State == "off" {
					t.Fatalf("connection ended: %s", w.Error)
				}
			case <-time.After(60 * time.Second):
				t.Fatalf("no %q event", state)
			}
		}
	}

	// Docker and k3s add routes of their own, which stay.
	const network = "ip route | grep -vE 'docker0|cni0|flannel'; cat /etc/resolv.conf"
	before := run(network)
	for _, step := range []string{"typed password", "saved password"} {
		started := time.Now()
		if err := g.Connect(j); err != nil {
			t.Fatal(err)
		}
		if w := until("connected"); w.Internet != "yes" {
			t.Errorf("%s: %+v", step, w)
		}
		t.Logf("%s: connected in %v", step, time.Since(started).Round(time.Millisecond))
		if step == "typed password" {
			t.Logf("route: %s", run("ip route get 1.1.1.1; ping -c 20 -i 0.2 -q $(ip route | sed -n 's/^default via \\([0-9.]*\\).*/\\1/p') | tail -2"))
			t.Logf("download: %s", run("curl -s -m 20 -o /dev/null -w '%{speed_download} B/s, %{size_download} bytes' https://speed.cloudflare.com/__down?bytes=20000000"))
			t.Logf("sizes: %s", run("for s in 100 372 380 388 400 900 1472; do ping -c 2 -W 1 -q -M do -s $s $(ip route | sed -n 's/^default via \\([0-9.]*\\).*/\\1/p') | grep -c ' 0% packet loss'; done | xargs"))
			for _, name := range []string{"docker", "k3s"} {
				started := time.Now()
				if err := g.AddOn(t.Context(), name, "start"); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				t.Logf("%s: ready after %v", name, time.Since(started).Round(time.Second))
			}
			t.Logf("container: %s", run("docker run -q --rm alpine sh -c 'traceroute -n -m 3 -w 1 1.1.1.1 2>&1 | tail -3; wget -T 8 -qO- http://example.com | head -c 15'"))
			t.Logf("pod: %s", run("kubectl -n kube-system wait --for=condition=Ready pod --all --timeout=90s; kubectl run t --image=alpine --restart=Never -- wget -T 8 -qO- http://example.com; kubectl wait --for=jsonpath={.status.phase}=Succeeded pod/t --timeout=60s; kubectl logs t | head -c 15"))
			if kubectl, err := exec.LookPath("kubectl"); err == nil {
				out, err := exec.Command(kubectl, "--kubeconfig", g.Kubeconfig(), "get", "nodes").CombinedOutput()
				t.Logf("kubectl on the Mac: %s %v", out, err)
			}
			if a, err := g.AddOns(t.Context()); err != nil {
				t.Error(err)
			} else {
				t.Logf("add-ons: %s %s", a.Docker, a.K3s)
			}
			gw, err := newGateway(g.BrowserProxy)
			if err != nil {
				t.Fatal(err)
			}
			client := http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{
				Scheme: "socks5h", User: url.UserPassword(proxyUser, gw.password), Host: gw.listener.Addr().String()})}}
			resp, err := client.Get("https://example.com/")
			if err != nil {
				t.Errorf("through the browser proxy: %v", err)
			} else {
				t.Logf("through the browser proxy: %s", resp.Status)
				resp.Body.Close()
			}
			gw.listener.Close()
		}
		g.Disconnect()
		until("off")
		if after := run(network); after != before {
			t.Errorf("routes after disconnecting:\n%s\nwant:\n%s", after, before)
		}
		j.Password = ""
	}

	store.Set(ssid, "not the password")
	if err := g.Connect(j); err != nil {
		t.Fatal(err)
	}
	for w := range events {
		if w.State == "off" {
			t.Logf("wrong password: %s", w.Error)
			if !strings.Contains(w.Error, "password") {
				t.Errorf("wrong password reported as %q", w.Error)
			}
			break
		}
	}
}
