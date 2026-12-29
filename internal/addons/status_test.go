package addons

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// paths has nothing in it yet. Its name is short: a socket's path has a limit.
func paths(t *testing.T) Paths {
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return Paths{Run: dir, Proc: filepath.Join(dir, "proc"), Markers: dir, Shared: filepath.Join(dir, "shared"),
		Docker: filepath.Join(dir, "d"), Tailscale: filepath.Join(dir, "t"), Kubeconfig: filepath.Join(dir, "k"), RegistryVersion: "3"}
}

func (p Paths) runs(t *testing.T, name, state string) {
	write(t, filepath.Join(p.Run, "addon-"+name+".pid"), "7\n")
	write(t, filepath.Join(p.Proc, "7", "status"), "Name:\tx\nState:\t"+state+"\n")
}

func serve(t *testing.T, socket string, answers map[string]string) {
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: answer(answers)}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
}

func answer(answers map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if text, ok := answers[r.URL.Path]; ok {
			fmt.Fprint(w, text)
			return
		}
		http.NotFound(w, r)
	})
}

func TestNothing(t *testing.T) {
	p := paths(t)
	s := p.Read(t.Context())
	want := Status{Docker{"absent", "", false, []Container{}}, K3s{"absent", "", []Node{}, []Pod{}},
		Registry{"absent", "", "localhost:5000", []Image{}}, Tailscale{State: "stopped"}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("got %+v", s)
	}
}

func TestState(t *testing.T) {
	p := paths(t)
	write(t, p.marker("k3s"), "v1.37.4+k3s1\n")
	if k := p.k3s(t.Context()); k.State != "stopped" || k.Version != "v1.37.4+k3s1" {
		t.Errorf("installed: %+v", k)
	}
	p.runs(t, "k3s", "S (sleeping)")
	if k := p.k3s(t.Context()); k.State != "starting" {
		t.Errorf("without an answer: %+v", k)
	}
	p.runs(t, "k3s", "Z (zombie)")
	if k := p.k3s(t.Context()); k.State != "stopped" {
		t.Errorf("a zombie: %+v", k)
	}
}

func TestDocker(t *testing.T) {
	p := paths(t)
	p.runs(t, "docker", "S")
	write(t, p.Shared, "")
	serve(t, p.Docker, map[string]string{
		"/version":         `{"Version":"29.1"}`,
		"/containers/json": `[{"Names":["/web"],"Image":"nginx","State":"running","Status":"Up 1 minute","Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":8080,"Type":"tcp"}]}]`,
	})
	want := Docker{"running", "29.1", true, []Container{{"web", "nginx", "Up 1 minute", "0.0.0.0:8080->80/tcp", true}}}
	if d := p.docker(t.Context()); !reflect.DeepEqual(d, want) {
		t.Errorf("got %+v", d)
	}
}

func TestPorts(t *testing.T) {
	for want, ports := range map[string][]port{
		"": nil,
		"4317-4318/tcp, 9411/tcp, 127.0.0.1:16686->16686/tcp": {{"127.0.0.1", 16686, 16686, "tcp"}, {"", 9411, 0, "tcp"}, {"", 4318, 0, "tcp"}, {"", 4317, 0, "tcp"}},
		"0.0.0.0:5001->5000/tcp, [::]:5001->5000/tcp":         {{"::", 5000, 5001, "tcp"}, {"0.0.0.0", 5000, 5001, "tcp"}},
		"0.0.0.0:80-81->80-81/tcp, 53/udp":                    {{"0.0.0.0", 80, 80, "tcp"}, {"0.0.0.0", 81, 81, "tcp"}, {"", 53, 0, "udp"}},
	} {
		got := showPorts(ports)
		if len(strings.Split(got, ", ")) != len(strings.Split(want, ", ")) {
			t.Errorf("got %q, want %q", got, want)
			continue
		}
		for part := range strings.SplitSeq(want, ", ") {
			if !strings.Contains(", "+got+", ", ", "+part+", ") {
				t.Errorf("got %q, want %q", got, want)
			}
		}
	}
}

func TestK3s(t *testing.T) {
	p := paths(t)
	p.runs(t, "k3s", "S")
	node := func(beat time.Time) string {
		return fmt.Sprintf(`{"items":[{"metadata":{"name":"gvx"},"status":{"nodeInfo":{"kubeletVersion":"v1"},"conditions":[{"type":"Ready","status":"True","lastHeartbeatTime":%q}]}}]}`, beat.UTC().Format(time.RFC3339))
	}
	answers := map[string]string{
		"/api/v1/nodes": node(time.Now().Add(-time.Hour)),
		"/api/v1/namespaces/default/serviceaccounts/default": `{}`,
		"/api/v1/pods": `{"items":[
			{"metadata":{"namespace":"b","name":"done"},"status":{"phase":"Succeeded","containerStatuses":[{"ready":false}]}},
			{"metadata":{"namespace":"a","name":"bad"},"status":{"phase":"Running","containerStatuses":[{"ready":true},{"ready":false,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}},
			{"metadata":{"namespace":"a","name":"good"},"status":{"phase":"Running","containerStatuses":[{"ready":true}]}}]}`,
	}
	s := httptest.NewTLSServer(answer(answers))
	defer s.Close()
	config := func(ca string) {
		pair := s.TLS.Certificates[0]
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
		write(t, p.Kubeconfig, fmt.Sprintf("clusters:\n- cluster:\n    certificate-authority-data: %s\n    server: %s\nusers:\n- user:\n    client-certificate-data: %s\n    client-key-data: %s\n",
			ca, s.URL, base64.StdEncoding.EncodeToString(cert), key(t, pair)))
	}
	config(base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))

	if k := p.k3s(t.Context()); k.State != "starting" || len(k.Pods) != 0 {
		t.Errorf("the node has not reported since the start: %+v", k)
	}
	answers["/api/v1/nodes"] = node(time.Now().Add(time.Second))
	want := []Pod{{"a", "bad", "CrashLoopBackOff", false}, {"a", "good", "Running", true}, {"b", "done", "Succeeded", true}}
	if k := p.k3s(t.Context()); k.State != "running" || !reflect.DeepEqual(k.Pods, want) || !reflect.DeepEqual(k.Nodes, []Node{{"gvx", "v1"}}) {
		t.Errorf("got %+v", k)
	}
	config("bm9uZQ==")
	if k := p.k3s(t.Context()); k.State != "starting" {
		t.Errorf("another certificate authority: %+v", k)
	}
}

func TestRegistry(t *testing.T) {
	p := paths(t)
	p.runs(t, "registry", "S")
	s := httptest.NewServer(answer(map[string]string{
		"/v2/_catalog": `{"repositories":["app","empty"]}`, "/v2/app/tags/list": `{"tags":["2","1"]}`, "/v2/empty/tags/list": `{"tags":null}`}))
	defer s.Close()
	p.Registry = s.URL
	if r := p.registry(t.Context()); r.State != "running" || r.Version != "3" || !reflect.DeepEqual(r.Images, []Image{{"app", []string{"1", "2"}}}) {
		t.Errorf("got %+v", r)
	}
}

func TestTailscale(t *testing.T) {
	p := paths(t)
	const path = "/localapi/v0/status"
	answers := map[string]string{}
	serve(t, p.Tailscale, answers)
	if s := p.tailscale(t.Context()); s.State != "starting" {
		t.Errorf("no answer yet: %+v", s)
	}
	answers[path] = `{"BackendState":"NeedsLogin"}`
	if s := p.tailscale(t.Context()); s.State != "login" {
		t.Errorf("logged out: %+v", s)
	}
	answers[path] = `{"BackendState":"Running","TailscaleIPs":["100.64.0.1"],"Self":{"DNSName":"box.example.ts.net."}}`
	if s := p.tailscale(t.Context()); !reflect.DeepEqual(s, Tailscale{"running", "box.example.ts.net", []string{"100.64.0.1"}}) {
		t.Errorf("got %+v", s)
	}
}

func key(t *testing.T, pair tls.Certificate) string {
	der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}
