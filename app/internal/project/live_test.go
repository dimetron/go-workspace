package project

import (
	"cmp"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/workspace"
)

// TestLive runs two workspaces side by side and works on a project in one.
// It needs the built tool and image, and the internet for one small clone.
func TestLive(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start two guests")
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
	other, err := w.Create("Other")
	if err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	for _, id := range []string{workspace.FirstWorkspace, other.ID} {
		if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
			t.Fatal(id, err)
		}
	}
	ctx, p := t.Context(), &Projects{w}
	shell := func(id, script string) string {
		out, err := p.bash(ctx, id, script)
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return strings.TrimSpace(string(out))
	}

	// The proxy for browser tabs starts with the first of them.
	helpers := func() string { return shell(workspace.FirstWorkspace, "pgrep -f '^wifi ' | wc -l") }
	if n := helpers(); n != "0" {
		t.Errorf("%s helpers run in a new workspace, want none", n)
	}
	g, err := w.Guest(workspace.FirstWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	conn, err := g.BrowserProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	conn.Write([]byte{5, 1, 0})
	answer := make([]byte, 2)
	if _, err := io.ReadFull(conn, answer); err != nil || answer[1] != 0 {
		t.Errorf("the proxy answered %v, %v", answer, err)
	}
	t.Logf("the first connection took %v", time.Since(began).Round(time.Millisecond))
	if n := helpers(); n != "1" {
		t.Errorf("%s helpers run with a browser tab, want 1", n)
	}

	project, err := p.Clone(ctx, workspace.FirstWorkspace, "git@github.com:octocat/Hello-World.git") // no SSH key: uses https
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Clone(ctx, workspace.FirstWorkspace, "octocat/no-such-repository-here"); err == nil || !strings.Contains(err.Error(), "sign-in") {
		t.Errorf("clone of a missing repository: %v", err)
	}
	if l, err := p.List(ctx, workspace.FirstWorkspace); err != nil || len(l) != 1 || l[0] != (Project{project.Name, "master", ""}) {
		t.Errorf("%+v %v", l, err)
	}
	if l, err := p.List(ctx, other.ID); err != nil || len(l) != 0 {
		t.Errorf("the other workspace has projects: %+v %v", l, err)
	}

	shell(workspace.FirstWorkspace, `cd /projects/Hello-World && echo more >> README && mkdir 'a b' && echo new > 'a b/ü.txt' && printf '\0' > bin && ln -s /etc/passwd link`)
	c, err := p.Changes(ctx, workspace.FirstWorkspace, project.Name)
	want := []Change{{"README", "M"}, {"a b/ü.txt", "U"}, {"bin", "U"}, {"link", "U"}}
	if err != nil || !c.Repository || c.Branch != "master" || !slices.Equal(c.Files, want) {
		t.Errorf("%+v %v", c, err)
	}
	for file, status := range map[string]string{"README": "M", "a b/ü.txt": "U"} {
		if d, err := p.Diff(ctx, workspace.FirstWorkspace, project.Name, file, status); err != nil || !strings.Contains(d, "\n+") {
			t.Errorf("%s: %q %v", file, d, err)
		}
	}
	if s, err := p.Read(ctx, workspace.FirstWorkspace, project.Name, "a b/ü.txt"); s != "new\n" || err != nil {
		t.Errorf("%q %v", s, err)
	}
	if _, err := p.Read(ctx, workspace.FirstWorkspace, project.Name, "bin"); err == nil {
		t.Error("read a binary file")
	}
	if f, err := p.Files(ctx, workspace.FirstWorkspace, project.Name, ""); err != nil || len(f) != 4 || f[0] != (Entry{Name: "a b", Dir: true}) {
		t.Errorf("%+v %v", f, err)
	}
	if r, err := p.Review(ctx, workspace.FirstWorkspace, project.Name); err != nil {
		t.Errorf("review: %v", err)
	} else {
		t.Logf("review: %+v", r)
	}

	// Worktrees: a new branch, one that only origin has, and one that is in use.
	fix, err := p.AddWorktree(ctx, workspace.FirstWorkspace, project.Name, "fix/some thing")
	if err == nil {
		t.Error("accepted a branch name with a space")
	}
	if fix, err = p.AddWorktree(ctx, workspace.FirstWorkspace, project.Name, "fix/thing"); err != nil {
		t.Fatal(err)
	}
	if b, err := p.Branches(ctx, workspace.FirstWorkspace, project.Name); err != nil || !slices.Contains(b, "test") {
		t.Errorf("%v %v", b, err)
	}
	if _, err := p.AddWorktree(ctx, workspace.FirstWorkspace, project.Name, "test"); err != nil {
		t.Error(err)
	}
	if got := shell(workspace.FirstWorkspace, `git -C /projects/Hello-World--test rev-parse --abbrev-ref '@{u}'`); got != "origin/test" {
		t.Errorf("upstream: %s", got)
	}
	for _, bad := range []string{"master", "", "-f", "a..b"} {
		if _, err := p.AddWorktree(ctx, workspace.FirstWorkspace, project.Name, bad); err == nil {
			t.Errorf("%q: made a worktree", bad)
		} else {
			t.Logf("%q: %v", bad, err)
		}
	}
	l, err := p.List(ctx, workspace.FirstWorkspace)
	if err != nil || !slices.Contains(l, fix) || len(l) != 3 {
		t.Errorf("%+v %v", l, err)
	}
	if c, err := p.Changes(ctx, workspace.FirstWorkspace, fix.Name); err != nil || c.Branch != "fix/thing" || len(c.Files) != 0 {
		t.Errorf("%+v %v", c, err)
	}
	if err := p.Remove(ctx, workspace.FirstWorkspace, project.Name); err == nil {
		t.Error("deleted a repository that has worktrees")
	}
	for _, name := range []string{fix.Name, "Hello-World--test"} {
		if err := p.Remove(ctx, workspace.FirstWorkspace, name); err != nil {
			t.Error(err)
		}
	}
	if got := shell(workspace.FirstWorkspace, `git -C /projects/Hello-World worktree list | wc -l; git -C /projects/Hello-World branch --list fix/thing`); strings.Fields(got)[0] != "1" || !strings.Contains(got, "fix/thing") {
		t.Errorf("after removing worktrees: %q", got)
	}

	// A terminal opens in the project.
	termCtx, hangUp := context.WithTimeout(ctx, 20*time.Second)
	defer hangUp()
	term := &typist{termCtx, make(chan []byte, 3), make(chan []byte, 1000)}
	term.in <- append([]byte{guest.FrameOpen}, "main/Hello-World"...)
	term.in <- []byte{guest.FrameResize, 0, 80, 0, 24}
	term.in <- append([]byte{guest.FrameInput}, "pwd; exit\n"...)
	if err := w.Terminal(term); err != nil {
		t.Error(err)
	}
	var screen string
	for len(term.out) > 0 {
		screen += string(<-term.out)
	}
	if !strings.Contains(screen, "/projects/Hello-World\r\n") {
		t.Errorf("terminal: %q", screen)
	}

	// Projects and the home folder outlive the guest.
	shell(workspace.FirstWorkspace, `touch /root/x`)
	if err := w.Start(workspace.FirstWorkspace, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	if got := shell(workspace.FirstWorkspace, `ls /root; cat '/projects/Hello-World/a b/ü.txt'`); got != "x\nnew" {
		t.Errorf("after a restart: %q", got)
	}
	if err := p.Remove(ctx, workspace.FirstWorkspace, project.Name); err != nil {
		t.Error(err)
	}
	if l, _ := p.List(ctx, workspace.FirstWorkspace); len(l) != 0 {
		t.Error("the project is still there")
	}
	if err := w.Delete(other.ID); err != nil {
		t.Error(err)
	}
}
