package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/workspace"
)

// TestLiveOpen opens branches of a public repository and syncs them with a
// server in the guest. It reads from GitHub and writes nothing there.
func TestLiveOpen(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "open") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	w := workspace.New(workspace.Config{
		Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	if err := w.Start(workspace.FirstWorkspace, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	p, ctx := &Projects{w}, t.Context()
	const address = "https://github.com/octocat/Hello-World"
	sh := func(script string) string {
		t.Helper()
		g, err := w.Guest(workspace.FirstWorkspace)
		if err != nil {
			t.Fatal(err)
		}
		out, err := g.Output(ctx, "sh", "-ec", script)
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return strings.TrimSpace(string(out))
	}
	open := func(branch, base string, want Project) {
		t.Helper()
		got, err := p.Open(ctx, workspace.FirstWorkspace, address, branch, base)
		if err != nil || got != want {
			t.Fatalf("%s from %s: %+v, %v", branch, base, got, err)
		}
		folder := "/projects/" + want.Name
		if b := sh("git -C " + folder + " symbolic-ref --short HEAD"); b != want.Branch {
			t.Errorf("%s has %s", folder, b)
		}
	}
	const name = "Hello-World"
	open("idea", "test", Project{name, "idea", ""}) // a clone, on a new branch
	if sh("cd /projects/Hello-World; git rev-parse HEAD") != sh("cd /projects/Hello-World; git rev-parse origin/test") {
		t.Error("idea does not start from test")
	}
	open("idea", "", Project{name, "idea", ""})
	open("test", "", Project{name + "--test", "test", name})
	open("fix/x", "master", Project{name + "--fix-x", "fix/x", name})
	open("pr-1", "refs/pull/1/head", Project{name + "--pr-1", "pr-1", name})
	for _, bad := range [][2]string{{"-x", ""}, {"a b", ""}, {"new", "nowhere"}, {"new", "--upload-pack=x"}, {"a..b", "master"}} {
		if q, err := p.Open(ctx, workspace.FirstWorkspace, address, bad[0], bad[1]); err == nil {
			t.Errorf("%q: %+v", bad, q)
		} else {
			t.Log(bad, err)
		}
	}
	if _, err := p.Open(ctx, workspace.FirstWorkspace, "https://example.com/other/Hello-World", "x", ""); err == nil {
		t.Error("took the project of another repository")
	}

	b, err := NewBoard(p, filepath.Join(dir, "projects.json"))
	if err != nil {
		t.Fatal(err)
	}
	if l := b.Checkouts(ctx); len(l) != 4 || l[0].Address != "github.com/octocat/hello-world" || l[0].Published {
		t.Errorf("%+v", l)
	}

	// From here on, the server is a folder in the guest.
	sh(`git config --global user.name T; git config --global user.email t@example.com; git config --global --add safe.directory '*'
		git clone -q --bare /projects/Hello-World /root/server.git
		cd /projects/Hello-World; git remote set-url origin /root/server.git; git commit -q --allow-empty -m one`)
	sync := func(ahead, behind int) {
		t.Helper()
		c, err := p.SyncBranch(ctx, workspace.FirstWorkspace, name)
		if err != nil || c.Upstream != "origin/idea" || c.Ahead != ahead || c.Behind != behind {
			t.Fatalf("%+v, %v", c, err)
		}
	}
	same := func() {
		t.Helper()
		if a, b := sh("git -C /projects/Hello-World rev-parse HEAD"), sh("git -C /root/server.git rev-parse idea"); a != b {
			t.Errorf("%s here and %s there", a, b)
		}
	}
	sync(0, 0) // publishes
	same()
	sh("cd /projects/Hello-World; git commit -q --allow-empty -m two")
	sync(0, 0) // pushes
	same()
	sh("git clone -q -b idea /root/server.git /root/other; cd /root/other; git commit -q --allow-empty -m three; git push -q")
	sync(0, 0) // pulls
	same()
	sh("cd /root/other; git commit -q --allow-empty -m four; git push -q; cd /projects/Hello-World; git commit -q --allow-empty -m five")
	if c, err := p.SyncBranch(ctx, workspace.FirstWorkspace, name); err == nil || c.Ahead != 1 || c.Behind != 1 {
		t.Errorf("both sides changed: %+v, %v", c, err)
	}
}
