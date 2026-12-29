package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaces(t *testing.T) {
	dir := t.TempDir()
	open := func() *Workspaces {
		w := New(Config{Cache: filepath.Join(dir, "cache"), File: filepath.Join(dir, "config", "w.json")})
		if err := w.Load(); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := open()
	if l := w.List(); len(l) != 1 || l[0].ID != FirstWorkspace || !l[0].Settings.Adapter {
		t.Fatalf("%+v", l)
	}
	a, err := w.Create("Client: Ünïcode & co")
	if err != nil || !WorkspaceID.MatchString(a.ID) || a.Settings.Adapter {
		t.Fatalf("%+v %v", a, err)
	}
	b, _ := w.Create("a very long name that goes on and on")
	c, _ := w.Create("???")
	d, _ := w.Create("!!!")
	for _, s := range []Workspace{b, c, d} {
		if !WorkspaceID.MatchString(s.ID) {
			t.Errorf("%+v", s)
		}
	}
	if c.ID == d.ID {
		t.Error("two workspaces share an ID")
	}
	for _, bad := range []string{"", "  ", "client: Ünïcode & co", "MAIN"} {
		if _, err := w.Create(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}

	kept, gone := filepath.Join(w.folder(b.ID), "x"), filepath.Join(w.folder(a.ID), "x")
	first := filepath.Join(w.folder(FirstWorkspace), "volumes")
	for _, d := range []string{kept, gone, first} {
		os.MkdirAll(d, 0o755)
	}
	if err := w.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("data of a deleted workspace is left")
	}
	for _, d := range []string{kept, first} {
		if _, err := os.Stat(d); err != nil {
			t.Error("deleting a workspace touched another one")
		}
	}
	for _, bad := range []string{"", "..", a.ID} {
		if err := w.Delete(bad); err == nil {
			t.Errorf("%q: deleted", bad)
		}
	}
	if l := open().List(); len(l) != 4 {
		t.Errorf("reopened: %+v", l)
	}
	os.WriteFile(w.File, []byte(`[{"id":"main","name":"M","settings":{"network":"local","subnets":"10.9.0.0/16"}}]`), 0o600)
	if l := open().List(); l[0].Net.Plan.Mac != "10.9.0.0/16" || l[0].Settings.OldSubnets != "" {
		t.Errorf("lost the old subnets: %+v", l)
	}
	os.WriteFile(w.File, []byte(`[{"id":"../../x","name":"evil"}]`), 0o600)
	if l := open().List(); len(l) != 1 || l[0].ID != FirstWorkspace {
		t.Errorf("accepted a damaged list: %+v", l)
	}
}

func TestAdopt(t *testing.T) {
	dir := t.TempDir()
	old, now := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	if err := adopt(old, now); err != nil {
		t.Error("nothing to adopt:", err)
	}
	os.MkdirAll(filepath.Join(old, "volumes"), 0o700)
	if err := adopt(old, now); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(now, "volumes")); err != nil {
		t.Error(err)
	}
	os.MkdirAll(old, 0o700)
	if err := adopt(old, now); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Error("replaced data that was there")
	}
}

func TestDeleteFirstWorkspace(t *testing.T) {
	for _, home := range []string{"", t.TempDir()} {
		cache := t.TempDir()
		file := filepath.Join(t.TempDir(), "workspaces.json")
		w := New(Config{Cache: cache, Home: home, File: file})
		if err := w.Load(); err != nil {
			t.Fatal(err)
		}
		if err := w.Delete(FirstWorkspace); err == nil {
			t.Error("the only workspace is gone")
		}
		other, err := w.Create("Other")
		if err != nil {
			t.Fatal(err)
		}
		volumes := map[string]string{}
		for _, id := range []string{FirstWorkspace, other.ID} {
			g, err := w.Guest(id)
			if err != nil {
				t.Fatal(err)
			}
			volumes[id] = g.Volumes()
			if err := os.MkdirAll(g.Volumes(), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		shared := filepath.Join(cache, "system.erofs")
		os.WriteFile(shared, nil, 0o600)
		if err := w.Delete(FirstWorkspace); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]bool{volumes[FirstWorkspace]: false, volumes[other.ID]: true, shared: true} {
			if _, err := os.Stat(path); (err == nil) != want {
				t.Errorf("%s: %v", path, err)
			}
		}
		again := New(Config{Cache: cache, Home: home, File: file})
		if err := again.Load(); err != nil || len(again.list) != 1 || again.list[0].ID != other.ID {
			t.Errorf("%+v, %v", again.list, err)
		}
	}
}

// output runs a command in a workspace.
func (w *Workspaces) output(ctx context.Context, id string, argv ...string) ([]byte, error) {
	g, err := w.Guest(id)
	if err != nil {
		return nil, err
	}
	return g.Output(ctx, argv...)
}
