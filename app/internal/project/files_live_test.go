package project

import (
	"cmp"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/files"
	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/proxy"
	"go-workspace/app/internal/workspace"
)

// TestLiveFiles edits files in a workspace, and reaches a server in it through
// the proxy for programs of the Mac.
func TestLiveFiles(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := workspace.New(workspace.Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = workspace.FirstWorkspace
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	ctx, p := t.Context(), &Projects{w}
	if _, err := p.bash(ctx, id, `mkdir -p "/projects/a-b/docs" && cd "/projects/a-b" && git init -q && echo one > 'x y.md' && echo two > docs/z.go && ln -s /etc/passwd link && echo '*.log' > .gitignore && touch n.log && printf '\000\001' > bin`); err != nil {
		t.Fatal(err)
	}
	names, err := p.Names(ctx, id, "a-b")
	if err != nil || !slices.Contains(names, "x y.md") || !slices.Contains(names, "docs/z.go") || slices.Contains(names, "n.log") {
		t.Errorf("names %q, %v", names, err)
	}
	f, err := p.Load(ctx, id, "a-b", "x y.md")
	if err != nil || f.Text != "one\n" {
		t.Fatalf("%+v %v", f, err)
	}
	v, err := p.Save(ctx, id, "a-b", "x y.md", "three\n", f.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Save(ctx, id, "a-b", "x y.md", "four\n", f.Version); err == nil || !strings.Contains(err.Error(), files.ErrChanged.Error()) {
		t.Errorf("saved over a newer file: %v", err)
	}
	if g, err := p.Load(ctx, id, "a-b", "x y.md"); err != nil || g.Text != "three\n" || g.Version != v {
		t.Errorf("%+v %v, want version %s", g, err, v)
	}
	if _, err := p.Save(ctx, id, "a-b", "docs/new.md", "n", ""); err != nil {
		t.Error("a new file: ", err)
	}
	if err := p.NewFolder(ctx, id, "a-b", "docs/more x"); err != nil {
		t.Error("a new folder: ", err)
	}
	if err := p.NewFolder(ctx, id, "a-b", "docs/new.md"); err == nil {
		t.Error("a new folder over a file")
	}
	if _, err := p.Save(ctx, id, "a-b", "docs/more x/f", "n", ""); err != nil {
		t.Error(err)
	}
	if err := p.Rename(ctx, id, "a-b", "docs/more x", "new.md"); err == nil {
		t.Error("renamed over a file")
	}
	if err := p.Rename(ctx, id, "a-b", "docs/more x", "-n 'y"); err != nil {
		t.Error("rename a folder: ", err)
	}
	if f, err := p.Load(ctx, id, "a-b", "docs/-n 'y/f"); err != nil || f.Text != "n" {
		t.Error("in the renamed folder: ", f, err)
	}
	if err := p.Rename(ctx, id, "a-b", "docs/-n 'y", "more x"); err != nil {
		t.Error(err)
	}
	if err := p.Rename(ctx, id, "a-b", "", "other"); err == nil {
		t.Error("renamed the project")
	}
	if err := p.Delete(ctx, id, "a-b", "docs/more x"); err != nil {
		t.Error("delete a folder: ", err)
	}
	if err := p.Delete(ctx, id, "a-b", "docs/more x"); err == nil || !strings.Contains(err.Error(), "any more") {
		t.Error("deleted twice: ", err)
	}
	if l, err := p.Files(ctx, id, "a-b", "docs"); err != nil || slices.ContainsFunc(l, func(e Entry) bool { return e.Name == "more x" }) {
		t.Error("still there: ", l, err)
	}
	if _, err := p.Save(ctx, id, "a-b", "docs/new.md", "n", ""); err == nil {
		t.Error("a new file replaced another one")
	}
	if _, err := p.Load(ctx, id, "a-b", "bin"); err == nil {
		t.Error("a program opened as text")
	}
	if b, err := p.Bytes(ctx, id, "a-b", "bin"); err != nil || string(b) != "\x00\x01" {
		t.Errorf("%q %v", b, err)
	}
	if l, err := p.Files(ctx, id, "", ""); err != nil {
		t.Errorf("the home folder: %v %v", l, err)
	}

	if ports, err := p.Servers(ctx, id); err != nil || len(ports) != 0 {
		t.Errorf("a new workspace has servers on %v, %v", ports, err)
	}
	if _, err := p.bash(ctx, id, `cd "/projects/a-b" && (setsid sh -c 'while :; do printf "HTTP/1.0 200 OK\r\nContent-Length: 5\r\n\r\nhello" | nc -l -p 8123; done' >/dev/null 2>&1 &) ; sleep 1`); err != nil {
		t.Fatal(err)
	}
	if ports, err := p.Servers(ctx, id); err != nil || !slices.Equal(ports, []int{8123}) {
		t.Errorf("servers on %v, %v", ports, err)
	}

	proxies, err := proxy.New(filepath.Join(dir, "proxies.json"), func(id string) (net.Conn, error) {
		g, err := w.Guest(id)
		if err != nil {
			return nil, err
		}
		return g.BrowserProxy()
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err := proxies.SetProxy(id, true)
	if err != nil || !state.On {
		t.Fatalf("%+v %v", state, err)
	}
	defer proxies.SetProxy(id, false)
	for _, address := range []string{"http://localhost:8123/", "http://example.com/", "https://example.com/"} {
		for _, scheme := range []string{"http", "socks5h"} {
			c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyURL(&url.URL{Scheme: scheme, Host: state.Address})}}
			r, err := c.Get(address)
			for range 5 { // nc serves one at a time, and has to start again
				if err == nil {
					break
				}
				time.Sleep(300 * time.Millisecond)
				r, err = c.Get(address)
			}
			if err != nil {
				t.Errorf("%s with %s: %v", address, scheme, err)
				continue
			}
			body, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if r.StatusCode != 200 || strings.Contains(address, "8123") && string(body) != "hello" {
				t.Errorf("%s with %s: %s %.40q", address, scheme, r.Status, body)
			}
		}
	}
	// SSH through the workspace: the server speaks first.
	c, err := proxies.Connect(id, "github.com:22")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	hello := make([]byte, 8)
	if _, err := io.ReadFull(c, hello); err != nil || string(hello) != "SSH-2.0-" {
		t.Errorf("%q %v", hello, err)
	}
}
