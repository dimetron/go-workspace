package command

import (
	"testing"

	"go-workspace/app/internal/project"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/control"
)

// A server has no window: its links come from the command line only.
func TestLinkMethods(t *testing.T) {
	links, err := remote.NewLinks(t.TempDir(), &project.Projects{Workspaces: workspace.New(workspace.Config{})})
	if err != nil {
		t.Fatal(err)
	}
	defer links.Close()
	m := linkMethods(links)
	do := func(method string, r control.Request) any {
		t.Helper()
		out, err := m[method](t.Context(), r)
		if err != nil {
			t.Fatal(method, err)
		}
		return out
	}
	list := func() []control.Link { return do("links", control.Request{}).([]control.Link) }

	k := do("link-create", control.Request{Name: "127.0.0.1"}).(control.Link)
	if k.Text == "" || k.Terminal || k.Address != "127.0.0.1" {
		t.Errorf("%+v", k)
	}
	both := do("link-create", control.Request{Name: "127.0.0.1", Terminal: true}).(control.Link)
	if l := list(); len(l) != 2 || !l[0].Terminal || l[1].Terminal || l[0].Text != "" {
		t.Errorf("%+v", l)
	}
	do("link-terminal", control.Request{Name: both.ID})
	if l := list(); l[0].Terminal {
		t.Error("the terminal is still allowed")
	}
	do("link-remove", control.Request{Name: both.ID})
	if l := list(); len(l) != 1 || l[0].ID != k.ID {
		t.Errorf("%+v", l)
	}
	if _, err := m["link-remove"](t.Context(), control.Request{Name: both.ID}); err == nil {
		t.Error("removed twice")
	}
}
