package workspace

import (
	"cmp"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/internal/profile"
)

// TestLiveMemory checks that a workspace leaves no ended processes behind,
// gives memory back, shows the memory that it really takes, and offers the
// profiles of its helper to this Mac but not to its own programs.
func TestLiveMemory(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{}, Emit: func(string, any) {},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	g, err := w.Guest(id)
	if err != nil {
		t.Fatal(err)
	}
	l, err := profile.Serve("127.0.0.1:0", func(string) (string, error) { return g.Current().ProfileSocket(), nil })
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	run := func(script string) string {
		t.Helper()
		out, err := w.output(ctx, id, "sh", "-c", script)
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return strings.TrimSpace(string(out))
	}
	memory := func() int64 {
		t.Helper()
		r, err := w.Resources()
		if err != nil || len(r.Each) != 1 {
			t.Fatalf("%+v %v", r, err)
		}
		return r.Each[0].Memory >> 20
	}

	run("for i in 1 2 3 4 5; do (sleep 0.3 &); done; sleep 1.5")
	if n := run(`grep -l '^State:.Z' /proc/[0-9]*/status 2>/dev/null | wc -l`); n != "0" {
		t.Errorf("%s ended processes are left", n)
	}

	split := func() (linux, kernel int64) {
		t.Helper()
		rows, err := w.MemoryUse()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			switch r.Kind {
			case "linux":
				linux = (r.RAM + r.Compressed) >> 20
			case "kernel":
				kernel = (r.RAM + r.Compressed) >> 20
			}
		}
		if linux == 0 || kernel == 0 {
			t.Fatalf("not split: %+v", rows)
		}
		return linux, kernel
	}

	linux, kernel := split()
	idle := memory()
	run("head -c 800M /dev/urandom >/dev/shm/x")
	full := memory()
	if full-idle < 750 || full-idle > 1100 {
		t.Errorf("800 MB in the workspace show as %d MB", full-idle)
	}
	linux2, kernel2 := split()
	if more := linux2 - linux; more < 750 || more > 900 || kernel2-kernel > 100 {
		t.Errorf("800 MB of a program: Linux from %d to %d MB, gVisor from %d to %d MB", linux, linux2, kernel, kernel2)
	}
	t.Logf("Linux from %d to %d MB, gVisor from %d to %d MB", linux, linux2, kernel, kernel2)
	run("rm /dev/shm/x")
	time.Sleep(recount + time.Second)
	after := memory()
	if after > idle+100 {
		t.Errorf("%d MB before the file, %d MB after it", idle, after)
	}
	t.Logf("idle %d MB, with a file of 800 MB %d MB, after it %d MB", idle, full, after)

	resp, err := http.Get("http://" + l.Addr().String() + "/workspace/" + id + "/debug/pprof/goroutine?debug=1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "gvx/pkg/sentry") {
		t.Errorf("not the profile of a helper: %.200s", b)
	}
	port := l.Addr().String()[strings.LastIndex(l.Addr().String(), ":"):]
	// Another port of the Mac shows that the way there works at all.
	other := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.Write([]byte("hello")) }))
	defer other.Close()
	if out := run("curl -s -m 5 http://10.0.2.2" + other.URL[strings.LastIndex(other.URL, ":"):]); out != "hello" {
		t.Errorf("the Mac answers %q", out)
	}
	if out := run("for h in 127.0.0.1 10.0.2.2 host.docker.internal; do curl -s -m 3 -H 'Host: localhost' http://$h" + port + "/debug/pprof/cmdline; done; true"); out != "" {
		t.Errorf("a program in the workspace reads the profiles: %q", out)
	}

	pid := g.Current().Pid
	w.StopAll()
	if regionMemory(int32(pid)) != 0 {
		t.Error("the helper still runs")
	}
}
