package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-workspace/app/internal/guest"
)

// macHome makes a temporary home folder with a project in it. It is in /Users,
// as only that can be shared.
func macHome(t *testing.T) string {
	t.Helper()
	cache, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	wd, _ := os.Getwd()
	if !guest.Within(wd, "/Users") {
		t.Skip("needs a checkout in /Users, not in ", cache)
	}
	home, err := os.MkdirTemp(wd, "home-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	for _, dir := range []string{"project/data", ".ssh", "Library/x"} {
		os.MkdirAll(filepath.Join(home, dir), 0o755)
	}
	os.WriteFile(filepath.Join(home, "project/config.yaml"), nil, 0o644)
	os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "innocent"))
	return home
}

func TestFolderFor(t *testing.T) {
	home := macHome(t)
	project := filepath.Join(home, "project")
	for _, c := range [][3]string{
		{project + "/config.yaml", project, project},
		{project + "/config.yaml", "", project},
		{project + "/data", "", project + "/data"},
		{project + "/data", project, project},
		{project + "/made/later", "", project},
		{project + "/data", home, project + "/data"}, // the home folder is not a project
	} {
		if got := folderFor(c[0], c[1]); got != c[2] {
			t.Errorf("%s in %q: %s, want %s", c[0], c[1], got, c[2])
		}
	}
}

func TestNeed(t *testing.T) {
	home := macHome(t)
	project := filepath.Join(home, "project")
	w := New(Config{File: filepath.Join(t.TempDir(), "w.json"), Cache: t.TempDir()})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	asked := []string{}
	yes := false
	w.Ask = func(_, folder string) bool { asked = append(asked, folder); return yes }
	need := func() error { return w.need(t.Context(), FirstWorkspace, []string{project + "/config.yaml"}, project) }
	for range 2 {
		if err := need(); err == nil || !strings.Contains(err.Error(), "workspace share main") {
			t.Error(err)
		}
	}
	if len(asked) != 1 {
		t.Errorf("asked %v, want one question", asked)
	}
	yes, w.asking.refused = true, nil
	for range 2 {
		if err := need(); err != nil {
			t.Error(err)
		}
	}
	list, _ := w.Shares(FirstWorkspace)
	if len(asked) != 2 || len(list) != 1 || list[0].Path != project {
		t.Errorf("asked %v, shares %v", asked, list)
	}
	if err := w.need(t.Context(), FirstWorkspace, []string{home + "/.ssh/id"}, ""); err == nil || len(asked) != 2 {
		t.Errorf("asked for keys: %v, %v", asked, err)
	}
	if err := w.Share(t.Context(), FirstWorkspace, project+"/data", false); err == nil {
		t.Error("shared a part of a shared folder")
	}
	if err := w.Unshare(t.Context(), FirstWorkspace, project); err != nil {
		t.Error(err)
	}
	if list, _ := w.Shares(FirstWorkspace); len(list) != 0 {
		t.Error(list)
	}
}
