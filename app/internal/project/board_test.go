package project

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBoard(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x/projects.json")
	open := func() *Board {
		b, err := NewBoard(nil, file)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := open()
	r, err := b.Add("owner/app")
	if err != nil {
		t.Fatal(err)
	}
	if same, err := b.Add("git@github.com:Owner/app.git"); err != nil || same.ID != r.ID {
		t.Error(same, err)
	}
	if other, err := b.Add("https://example.com/else/app"); err != nil || other.ID != "app-2" {
		t.Error(other, err)
	}
	for _, bad := range []string{"", "x", "https://token@github.com/a/b", "-x/y z"} {
		if _, err := b.Add(bad); err == nil {
			t.Errorf("%q: added", bad)
		}
	}

	r, err = b.SaveMilestone(r.ID, Milestone{Name: " v1 ", Due: "2027-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	v1 := r.Milestones[0].ID
	for _, title := range []string{"c", "b", "a"} {
		if r, err = b.SaveTask(r.ID, Task{Title: title, Milestone: v1}); err != nil {
			t.Fatal(err)
		}
	}
	order := func(want string) {
		t.Helper()
		var got []string
		for _, t := range r.Tasks {
			got = append(got, t.Title+":"+t.State)
		}
		if s := strings.Join(got, " "); s != want {
			t.Error(s)
		}
	}
	order("a:todo b:todo c:todo")
	id := func(title string) int {
		return r.Tasks[slices.IndexFunc(r.Tasks, func(t Task) bool { return t.Title == title })].ID
	}
	r, _ = b.MoveTask(r.ID, id("a"), "doing", 0)
	order("b:todo c:todo a:doing")
	r, _ = b.MoveTask(r.ID, id("c"), "doing", id("a"))
	order("b:todo c:doing a:doing")
	r, _ = b.MoveTask(r.ID, id("c"), "doing", id("c"))
	order("b:todo c:doing a:doing")
	if _, err := b.MoveTask(r.ID, id("c"), "nowhere", 0); err == nil {
		t.Error("moved nowhere")
	}
	for _, bad := range []Task{{}, {Title: "x", State: "y"}, {Title: "x", Milestone: 99}, {ID: 99, Title: "x"}} {
		if _, err := b.SaveTask(r.ID, bad); err == nil {
			t.Errorf("%+v: saved", bad)
		}
	}
	if r, err = b.DeleteMilestone(r.ID, v1); err != nil || r.Tasks[0].Milestone != 0 || len(r.Milestones) != 0 {
		t.Error(r, err)
	}
	r, _ = b.DeleteTask(r.ID, id("b"))
	b = open()
	r = b.Repositories()[0]
	order("c:doing a:doing")
	if err := b.Remove(r.ID); err != nil || len(open().Repositories()) != 1 {
		t.Error(err)
	}
}

func TestBranchFor(t *testing.T) {
	for want, task := range map[string]Task{
		"7-crash-at-start": {ID: 1, Issue: 7, Title: "Crash: at start!"},
		"task-4":           {ID: 4, Title: "日本"},
	} {
		if got := branchFor(task); got != want {
			t.Error(got)
		}
	}
}

func TestParseRefs(t *testing.T) {
	r := parseRefs("ref: refs/heads/main\tHEAD\nabc\tHEAD\nabc\trefs/heads/dev\nabc\trefs/heads/feature/x\nabc\trefs/heads/main\n")
	if r.Default != "main" || !slices.Equal(r.Branches, []string{"main", "dev", "feature/x"}) {
		t.Errorf("%+v", r)
	}
}
