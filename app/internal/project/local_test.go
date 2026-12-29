package project

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLocalTasks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Application Support #1?") // as in the real path, and worse
	open := func() *Board {
		b, err := NewBoard(nil, filepath.Join(dir, "projects.json"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if b.local.db != nil {
				b.local.db.Close()
			}
		})
		return b
	}
	b := open()
	if l := b.List(); len(l) != 1 || !l[0].Local || l[0].Problem != "" || l[0].Tasks == nil || l[0].Milestones == nil {
		t.Fatalf("%+v", l)
	}
	if s, err := os.Stat(filepath.Join(dir, "tasks.db")); err != nil || s.Mode().Perm() != 0o600 {
		t.Error(s, err)
	}
	r, err := b.SaveMilestone(LocalID, Milestone{Name: "home", Due: "2027-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	home := r.Milestones[0].ID
	ids := map[string]int{}
	for _, title := range []string{"c", "b", "a'; DROP TABLE tasks; --"} {
		if r, err = b.SaveTask(LocalID, Task{Title: title, Notes: "日本\n" + title, Milestone: home}); err != nil {
			t.Fatal(err)
		}
		ids[title[:1]] = r.Tasks[0].ID
	}
	if _, err := b.MoveTask(LocalID, ids["c"], "doing", ids["b"]); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DeleteTask(LocalID, ids["a"]); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveTask(LocalID, Task{Title: ""}); err == nil {
		t.Error("a task without a title")
	}
	if _, err := b.MoveTask(LocalID, 99, "done", 0); err != errNoTask {
		t.Error(err)
	}

	check := func(b *Board) {
		t.Helper()
		var got []string
		for _, x := range b.List()[0].Tasks {
			got = append(got, x.Title+":"+x.State+":"+x.Notes)
		}
		if s := strings.Join(got, "|"); s != "c:doing:日本\nc|b:todo:日本\nb" {
			t.Errorf("%q", s)
		}
	}
	check(b)
	check(open()) // from the file, as after a restart

	// The number of a deleted task is not used again.
	r, err = open().SaveTask(LocalID, Task{Title: "new"})
	if err != nil || r.Tasks[0].ID <= ids["a"] {
		t.Error(r.Tasks, err)
	}
	if name, err := b.BranchFor(LocalID, r.Tasks[0].ID); err != nil || name != "new" {
		t.Error(name, err)
	}
	if r, err = b.DeleteMilestone(LocalID, home); err != nil || len(r.Milestones) != 0 || r.Tasks[1].Milestone != 0 {
		t.Error(r, err)
	}

	// It is no repository.
	if err := b.Remove(LocalID); err == nil {
		t.Error("removed")
	}
	if len(b.Repositories()) != 0 {
		t.Error("it is among the repositories")
	}
	if _, err := b.Named(LocalID); err == nil {
		t.Error("the command line finds it")
	}
	if _, err := b.Branches(t.Context(), LocalID); err == nil {
		t.Error("it has branches")
	}
	if _, err := b.Sync(t.Context(), LocalID); err == nil {
		t.Error("synced")
	}
}

func TestLocalTasksAtOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "projects.json")
	var wg sync.WaitGroup
	for range 4 { // four apps with ten changes each
		b, err := NewBoard(nil, file)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for range 10 {
				if _, err := b.SaveTask(LocalID, Task{Title: "x"}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	b, _ := NewBoard(nil, file)
	if n := len(b.List()[0].Tasks); n != 40 {
		t.Errorf("%d tasks", n)
	}
}

func TestLocalTasksDamaged(t *testing.T) {
	file := filepath.Join(t.TempDir(), "projects.json")
	db := filepath.Join(filepath.Dir(file), "tasks.db")
	text := strings.Repeat("this is no database ", 100)
	os.WriteFile(db, []byte(text), 0o600)
	b, err := NewBoard(nil, file)
	if err != nil {
		t.Fatal("the app would not start: ", err)
	}
	if _, err := b.Add("owner/app"); err != nil {
		t.Error(err)
	}
	if l := b.List(); len(l) != 2 || !strings.Contains(l[0].Problem, "tasks.db") {
		t.Errorf("%+v", l)
	}
	if _, err := b.SaveTask(LocalID, Task{Title: "x"}); err == nil {
		t.Error("saved into a damaged file")
	}
	if got, _ := os.ReadFile(db); string(got) != text {
		t.Error("the damaged file was changed")
	}
}
