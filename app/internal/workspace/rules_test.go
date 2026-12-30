package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"go-workspace/internal/netwatch"
)

func TestExportRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	var offered string
	w := New(Config{})
	w.Save = func(_, name string) (string, error) { offered = name; return path, nil }
	p := netwatch.Policy{Deny: true, Rules: []netwatch.Rule{{App: "/usr/bin/git", Host: "github.com", Allow: true}, {Host: "example.com"}}}
	if got, err := w.ExportRules("a/b", p); err != nil || got != path || offered != "a-b rules.json" {
		t.Fatalf("%q %q %v", got, offered, err)
	}
	b, err := os.ReadFile(path)
	var f ruleFile
	if err != nil || json.Unmarshal(b, &f) != nil {
		t.Fatalf("%s %v", b, err)
	}
	if f.Workspace != "a/b" || !f.Deny || len(f.Rules) != 2 || f.Rules[0].Host != "example.com" || !f.Rules[1].Allow || p.Rules[0].App == "" {
		t.Errorf("%s", b)
	}
	os.Remove(path)
	w.Save = func(_, _ string) (string, error) { return "", nil } // cancelled
	if got, err := w.ExportRules("x", p); got != "" || err != nil {
		t.Errorf("%q %v", got, err)
	}
	w.Save = func(_, _ string) (string, error) { return filepath.Join(path, "missing"), nil }
	if _, err := w.ExportRules("x", p); err == nil {
		t.Error("no error for a folder that does not exist")
	}
}

func TestSaveEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.ndjson")
	os.WriteFile(path, []byte("something longer from before"), 0o644)
	w := New(Config{})
	w.Save = func(_, name string) (string, error) { return path, nil }
	if got, err := w.SaveEvents("a/b", "{}\n"); err != nil || got != path {
		t.Fatalf("%q %v", got, err)
	}
	b, _ := os.ReadFile(path)
	if info, err := os.Stat(path); err != nil || string(b) != "{}\n" || info.Mode().Perm() != 0o600 {
		t.Errorf("%q %v %v", b, info.Mode(), err)
	}
	w.Save = func(_, _ string) (string, error) { return "", nil } // cancelled
	if got, err := w.SaveEvents("x", ""); got != "" || err != nil {
		t.Errorf("%q %v", got, err)
	}
}
