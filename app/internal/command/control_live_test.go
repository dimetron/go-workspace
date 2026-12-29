package command

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/proxy"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/control"
)

// TestLiveCommandLine controls an app of its own with the built tool.
func TestLiveCommandLine(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp("", "cli") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home) // the socket of the user's app stays out of this
	w := workspace.New(workspace.Config{
		Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"), Cache: home,
		File: filepath.Join(home, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	b, err := project.NewBoard(&project.Projects{Workspaces: w}, filepath.Join(home, "projects.json"))
	if err != nil {
		t.Fatal(err)
	}
	cli := func(code int, want string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), w.Tool, args...)
		cmd.Stdin = strings.NewReader("typed\n")
		out, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != code || !strings.Contains(string(out), want) {
			t.Errorf("%v: %d\n%s", args, cmd.ProcessState.ExitCode(), out)
		}
	}
	cli(1, "is not running", "workspace", "list")
	links, err := remote.NewLinks(home, b.Projects)
	if err != nil {
		t.Fatal(err)
	}
	defer links.Close()
	proxies, err := proxy.New(filepath.Join(t.TempDir(), "proxies.json"), func(id string) (net.Conn, error) {
		g, err := w.Guest(id)
		if err != nil {
			return nil, err
		}
		return g.BrowserProxy()
	})
	if err != nil {
		t.Fatal(err)
	}
	go Listen(w, b, links, proxies)
	socket, _ := control.Socket()
	for range 100 {
		if control.Call(t.Context(), socket, "projects", control.Request{}, nil) == nil {
			break
		}
	}
	if s, err := os.Stat(socket); err != nil || s.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", s, err)
	}
	const address = "https://github.com/octocat/Hello-World"
	cli(0, "main  Main  stopped", "workspace", "list")
	cli(0, "Hello-World", "project", "add", address)
	cli(1, "is not running", "workspace", "exec", "main", "true")
	cli(0, "idea is in /projects/Hello-World of try-it", "sandbox", "create", "Try it", "--project", "Hello-World", "--branch", "idea", "--from", "test")
	cli(0, "/projects/Hello-World\ntyped", "ws", "exec", "try it", "-p", "Hello-World", "--", "sh", "-c", "pwd; cat")
	cli(3, "", "ws", "exec", "try-it", "--", "sh", "-c", "exit 3")
	cli(0, ".local/bin", "ws", "exec", "try-it", "printenv", "PATH")
	cli(0, "test is in /projects/Hello-World--test", "project", "open", "hello-world", "--in", "try-it", "--branch", "test")
	cli(0, "is running", "workspace", "start", "try-it") // it stays as it is
	cli(0, "Hello-World--test  test", "project", "list", "--in", "try-it")
	cli(1, "Add --yes", "project", "remove", "Hello-World--test", "--in", "try-it")
	cli(0, "", "project", "remove", "Hello-World--test", "--in", "try-it", "--yes")
	cli(1, "there is no project", "project", "remove", "..", "--in", "try-it", "--yes")
	cli(1, "", "ws", "exec", "try-it", "test", "-e", "/projects/Hello-World--test")
	cli(0, "is paused", "workspace", "pause", "try-it")
	cli(1, "is paused", "ws", "exec", "try-it", "true")
	cli(0, "is running", "workspace", "resume", "try-it")
	cli(0, "", "ws", "exec", "try-it", "true")
	cli(0, "is paused", "workspace", "pause", "try-it") // it can stop from here
	cli(0, "stopped", "workspace", "stop", "try-it")
	cli(1, "not running", "workspace", "pause", "try-it")
	cli(0, "", "workspace", "remove", "try-it", "--yes")
	cli(0, "", "project", "remove", "Hello-World", "--yes")
	cli(1, "there is no workspace", "workspace", "start", "try-it")
	if len(w.List()) != 1 || len(b.Repositories()) != 0 {
		t.Errorf("%+v %+v", w.List(), b.Repositories())
	}
}
