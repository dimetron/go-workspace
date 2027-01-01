package workspace

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/internal/tabs"
)

// TestLiveTabs asks for a browser tab in a real workspace, also after a pause and
// a restart. There is no window here, so the answers are made up.
func TestLiveTabs(t *testing.T) {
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
		File: filepath.Join(dir, "workspaces.json"),
	})
	w.Tabs = func(_ context.Context, workspace string, r tabs.Request) tabs.Answer {
		if r.Do == tabs.Text {
			return tabs.Answer{Text: strings.Repeat("x", 3<<20)}
		}
		return tabs.Answer{Tabs: []tabs.Tab{{ID: 7, URL: r.Address, Title: workspace + "/" + r.Project}}}
	}
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	check := func(when string) {
		t.Helper()
		script := "mkdir -p /projects/shop && cd /projects/shop && browser open example.com && browser text 7 | wc -c && stat -c %a " + tabs.Socket
		want := "7\texample.com\tmain/shop\n3145729\n600\n"
		for try := 0; ; try++ { // it starts a moment after the workspace
			out, err := w.output(t.Context(), id, "sh", "-c", script)
			if err == nil && string(out) == want {
				return
			}
			if try == 20 {
				t.Fatalf("%s: %q %v", when, out, err)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	for _, when := range []string{"start", "restart"} {
		if err := w.Start(id, guest.Settings{Network: "none"}); err != nil {
			t.Fatal(err)
		}
		check(when)
		if err := w.Pause(id); err != nil {
			t.Fatal(err)
		}
		if err := w.Resume(id); err != nil {
			t.Fatal(err)
		}
		check("resume after " + when)
		if err := w.Stop(id); err != nil {
			t.Fatal(err)
		}
	}
}
