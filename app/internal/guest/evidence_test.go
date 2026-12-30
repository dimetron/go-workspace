package guest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/internal/netwatch"
)

// testImage writes an OCI archive with programs, by path, and returns its path.
func testImage(t *testing.T, programs map[string]string) string {
	t.Helper()
	pack := func(files map[string]string) []byte {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for name, content := range files {
			w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))})
			w.Write([]byte(content))
		}
		w.Close()
		return b.Bytes()
	}
	var layer bytes.Buffer
	z := gzip.NewWriter(&layer)
	z.Write(pack(programs))
	z.Close()
	files := map[string]string{}
	add := func(content string) string {
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
		files["blobs/sha256/"+sum] = content
		return `{"digest":"sha256:` + sum + `"}`
	}
	files["index.json"] = `{"manifests":[` + add(`{"layers":[`+add(layer.String())+`]}`) + `]}`
	name := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(name, pack(files), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func sum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func TestDetails(t *testing.T) {
	g := New(Config{Image: testImage(t, map[string]string{"usr/bin/curl": "curl", "bin/busybox": "busybox"})}, Net{})
	at := time.Date(2026, 1, 2, 3, 4, 10, 0, time.UTC)
	use := func(app, content, container, host string, pid int32) {
		at = at.Add(time.Second)
		p := netwatch.Process{App: app, PID: pid, Started: at, Details: netwatch.Details{Container: container, File: netwatch.File{SHA256: sum(content)}}}
		g.Traffic.add([]netwatch.Record{{App: app, SHA256: sum(content), Host: host, Protocol: "tcp", Port: 443, Allowed: 1, Last: at, Processes: []netwatch.Process{p}}})
	}
	origin := func(app string) string {
		var all []string
		d := g.Details(app)
		for ; d.Comparing; d = g.Details(app) {
			time.Sleep(time.Millisecond)
		}
		for _, f := range d.Files {
			all = append(all, strings.TrimSpace(f.Origin+" "+f.ImagePath))
		}
		return strings.Join(all, ", ")
	}
	use("/usr/bin/curl", "curl", "", "example.com", 1)
	use("/bin/busybox:wget", "busybox", "", "example.com", 2)
	use("/tmp/x", "curl", "", "example.com", 3)
	use("/opt/tool", "tool", "", "example.com", 4)
	for app, want := range map[string]string{"/usr/bin/curl": "image", "/bin/busybox:wget": "image", "/tmp/x": "renamed /usr/bin/curl", "/opt/tool": "other", "/none": ""} {
		if got := origin(app); got != want {
			t.Errorf("%s: %q", app, got)
		}
	}
	use("/usr/bin/curl", "container's curl", "c0", "example.com", 5)
	if got := origin("/usr/bin/curl"); got != "other, image" {
		t.Errorf("a container has its own files: %q", got)
	}
	use("/usr/bin/curl", "evil", "", "bad.test", 6)
	d := g.Details("/usr/bin/curl")
	if got := origin("/usr/bin/curl"); got != "changed, other, image" || len(d.Processes) != 3 || d.Processes[0].PID != 6 || d.Processes[0].Hosts[0] != "bad.test" {
		t.Errorf("%q %+v", got, d.Processes)
	}
	// The rules and the list go by the path, whatever is in the file.
	for _, p := range g.ListTraffic().Programs {
		if p.App == "/usr/bin/curl" && (len(p.Hosts) != 2 || len(p.Hosts[1].Ports) != 1 || p.Allowed != 3) {
			t.Errorf("%+v", p)
		}
	}
	if n := len(g.History()); n != 6 {
		t.Errorf("%d entries: another file must have its own", n)
	}
	for i := range maxProcesses + 10 {
		use("/opt/many", "tool", "", "example.com", int32(100+i))
	}
	if n := len(g.Traffic.processes); n != maxProcesses {
		t.Errorf("%d processes are kept", n)
	}
	if n := len(g.Details("/opt/many").Processes); n != maxProcessesShown {
		t.Errorf("%d processes are shown", n)
	}
	g.ClearTraffic()
	if d = g.Details("/usr/bin/curl"); d.Files == nil || len(d.Files)+len(d.Processes) != 0 {
		t.Errorf("clearing left %+v", d)
	}
	g.Image = "missing"
	use("/usr/bin/curl", "curl", "", "example.com", 1)
	if got := origin("/usr/bin/curl"); got != "" {
		t.Errorf("without the image nothing can be told: %q", got)
	}
}

func TestEvents(t *testing.T) {
	g := New(Config{}, Net{})
	at := time.Date(2026, 1, 2, 3, 4, 10, 0, time.UTC)
	p := netwatch.Process{App: "/usr/bin/curl", PID: 7, Started: at, UID: 1000, Parents: []netwatch.Parent{{PID: 1, App: "/bin/sh"}},
		Details: netwatch.Details{Command: "curl <x>", Container: "c0", File: netwatch.File{SHA256: "ab"}}}
	r := netwatch.Record{App: p.App, SHA256: "ab", Host: "example.com", Address: "192.0.2.1", Protocol: "tcp", Port: 443, Via: "phone",
		Allowed: 2, Denied: 1, Sent: 10, Received: 20, Last: at, Processes: []netwatch.Process{p}}
	unknown := netwatch.Record{Host: "192.0.2.9", Address: "192.0.2.9", Protocol: "udp", Port: 53, Denied: 1, Last: at}
	g.Traffic.add([]netwatch.Record{r, unknown})
	text, err := g.Events("shop")
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if err != nil || len(lines) != 3 {
		t.Fatalf("%v\n%s", err, text)
	}
	const process = `"process":{"command_line":"curl <x>","executable":"/usr/bin/curl","hash":{"sha256":"ab"},"name":"curl","parent":{"executable":"/bin/sh","pid":1},"pid":7,"start":"2026-01-02T03:04:10Z","user":{"id":"1000"}}`
	if !strings.Contains(lines[0], `"action":"connection-denied"`) || strings.Contains(lines[0], "bytes") || !strings.Contains(lines[0], process) {
		t.Error(lines[0])
	}
	if !strings.Contains(lines[1], `"destination":{"bytes":20,"domain":"example.com","ip":"192.0.2.1","port":443}`) || !strings.Contains(lines[1], `"way_out":"phone"`) || !strings.Contains(lines[1], `"container":{"id":"c0"}`) {
		t.Error(lines[1])
	}
	if strings.Contains(lines[2], "domain") || strings.Contains(lines[2], "process") {
		t.Error(lines[2])
	}
	second := p
	second.PID = 8
	r.Processes = []netwatch.Process{second}
	g.Traffic.add([]netwatch.Record{r})
	text, _ = g.Events("shop")
	var e struct {
		Process struct{ Pid int }
		Own     struct{ Processes []any } `json:"go_workspace"`
	}
	if json.Unmarshal([]byte(strings.SplitN(text, "\n", 2)[0]), &e) != nil || e.Process.Pid != 0 || len(e.Own.Processes) != 2 {
		t.Errorf("which of two processes it was is not known: %s", text)
	}
}
