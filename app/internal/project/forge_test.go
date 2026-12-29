package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// server is a small GitHub or GitLab.
type server struct {
	t          *testing.T
	gitlab     bool
	issues     []map[string]any
	milestones []map[string]any
	requests   []map[string]any
	writes     []string
	broken     bool // refuses all changes
}

func (s *server) call(_ context.Context, f forge, method, path string, body any) ([]byte, error) {
	prefix, number := "repos/o/app/", "number"
	if s.gitlab {
		prefix, number = "projects/o%2Fapp/", "iid"
	}
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok || f.gitlab != s.gitlab {
		s.t.Errorf("asked for %s", path)
	}
	u, _ := url.Parse(rest)
	kind, id, one := strings.Cut(u.Path, "/")
	list := map[string]*[]map[string]any{"issues": &s.issues, "milestones": &s.milestones, "pulls": &s.requests, "merge_requests": &s.requests}[kind]
	fields := map[string]any{}
	if body != nil {
		b, _ := json.Marshal(body)
		json.Unmarshal(b, &fields)
		s.writes = append(s.writes, method+" "+rest+" "+string(b))
		if s.broken {
			return nil, errors.New("not allowed")
		}
	}
	find := func(n int) map[string]any {
		for _, i := range *list {
			if fmt.Sprint(i[number]) == strconv.Itoa(n) {
				return i
			}
		}
		return nil
	}
	put := func(i map[string]any) {
		for k, v := range fields {
			switch k {
			case "state_event":
				i["state"] = map[any]string{"close": "closed", "reopen": "opened"}[v]
			case "milestone", "milestone_id":
				delete(i, "milestone")
				for _, m := range s.milestones {
					if key := map[bool]string{true: "id", false: "number"}[s.gitlab]; v != nil && fmt.Sprint(m[key]) == fmt.Sprint(v) {
						i["milestone"] = m
					}
				}
			default:
				i[k] = v
			}
		}
	}
	switch {
	case method == "POST":
		n := len(*list) + 1
		i := map[string]any{number: n, "state": map[bool]string{true: "opened", false: "open"}[s.gitlab], "html_url": "https://x/" + strconv.Itoa(n)}
		if kind == "milestones" {
			i = map[string]any{map[bool]string{true: "id", false: "number"}[s.gitlab]: n + 70}
		}
		put(i)
		*list = append(*list, i)
		return json.Marshal(i)
	case one:
		n, _ := strconv.Atoi(id)
		i := find(n)
		if i == nil {
			return nil, errors.New("not found")
		}
		put(i)
		return json.Marshal(i)
	}
	page, _ := strconv.Atoi(u.Query().Get("page"))
	size, _ := strconv.Atoi(u.Query().Get("per_page"))
	found := []map[string]any{}
	for _, i := range *list {
		if want := u.Query().Get("state"); want == "" || want == "all" || i["state"] == nil || i["state"] == want {
			found = append(found, i)
		}
	}
	return json.Marshal(found[min((page-1)*size, len(found)):min(page*size, len(found))])
}

func TestSync(t *testing.T) {
	for _, gitlab := range []bool{false, true} {
		host, open, number := "github.com", "open", "number"
		if gitlab {
			host, open, number = "gitlab.com", "opened", "iid"
		}
		s := &server{t: t, gitlab: gitlab}
		b, err := NewBoard(nil, filepath.Join(t.TempDir(), "p.json"))
		if err != nil {
			t.Fatal(err)
		}
		b.call = s.call
		r, err := b.Add("https://" + host + "/o/app")
		if err != nil {
			t.Fatal(err)
		}
		check := func(what string, err error, want string, writes int) {
			t.Helper()
			if err != nil {
				t.Errorf("%s, %s: %v", host, what, err)
			}
			got := []string{}
			for _, x := range r.Tasks {
				got = append(got, fmt.Sprintf("%s/%s/%s", x.Title, x.State, r.state(x).Milestone))
			}
			if g := strings.Join(got, " "); g != want {
				t.Errorf("%s, %s:\n got %s\nwant %s", host, what, g, want)
			}
			if len(s.writes) != writes {
				t.Errorf("%s, %s: sent %q", host, what, s.writes)
			}
			s.writes = nil
		}
		edit := func(title string, change func(*Task)) {
			t.Helper()
			x := r.Tasks[slices.IndexFunc(r.Tasks, func(x Task) bool { return x.Title == title })]
			change(&x)
			if r, err = b.SaveTask(r.ID, x); err != nil {
				t.Fatal(err)
			}
		}
		s.issues = []map[string]any{
			{number: 1, "title": "a", "state": open, "milestone": map[string]any{"title": "v1"}},
			{number: 2, "title": "b", "state": open},
			{number: 3, "title": "old", "state": "closed"},
		}
		if !gitlab {
			s.issues = append(s.issues, map[string]any{number: 4, "title": "a pull request", "state": open, "pull_request": map[string]any{}})
		}
		if r, err = b.SaveTask(r.ID, Task{Title: "private"}); err != nil {
			t.Fatal(err)
		}
		r, err = b.Sync(t.Context(), r.ID)
		check("first", err, "private/todo/ a/todo/v1 b/todo/", 0)
		r, err = b.Sync(t.Context(), r.ID)
		check("again", err, "private/todo/ a/todo/v1 b/todo/", 0)

		edit("a", func(x *Task) { x.State = "doing" })
		r, err = b.Sync(t.Context(), r.ID)
		check("columns are not sent", err, "private/todo/ a/doing/v1 b/todo/", 0)

		// Each side changes something else.
		edit("a", func(x *Task) { x.State = "done" })
		s.issues[0]["title"] = "A"
		s.issues[1]["state"] = "closed"
		s.milestones = []map[string]any{{"number": 5, "id": 5, "title": "v1"}}
		r, err = b.Sync(t.Context(), r.ID)
		check("both", err, "private/todo/ A/done/v1 b/done/", 1)
		if s.issues[0]["state"] != "closed" || s.issues[0]["title"] != "A" {
			t.Errorf("%s: %v", host, s.issues[0])
		}

		// Both change the same.
		edit("b", func(x *Task) { x.Title = "mine" })
		s.issues[1]["title"] = "theirs"
		r, err = b.Sync(t.Context(), r.ID)
		check("conflict", err, "private/todo/ A/done/v1 theirs/done/", 0)

		// What cannot be sent is sent later.
		edit("theirs", func(x *Task) { x.State = "todo" })
		s.broken = true
		r, err = b.Sync(t.Context(), r.ID)
		if err == nil {
			t.Error("no error")
		}
		check("refused", nil, "private/todo/ A/done/v1 theirs/todo/", 1)
		s.broken = false
		r, err = b.Sync(t.Context(), r.ID)
		check("sent later", err, "private/todo/ A/done/v1 theirs/todo/", 1)
		if s.issues[1]["state"] != open {
			t.Errorf("%s: %v", host, s.issues[1])
		}

		// Publishing makes the milestone, too.
		if r, err = b.SaveMilestone(r.ID, Milestone{Name: "v2", Due: "2027-02-01"}); err != nil {
			t.Fatal(err)
		}
		edit("private", func(x *Task) { x.Milestone, x.Notes = r.milestone("v2", ""), "why" })
		r, err = b.Publish(t.Context(), r.ID, r.Tasks[0].ID)
		check("publish", err, "private/todo/v2 A/done/v1 theirs/todo/", 2)
		if r.Tasks[0].Issue == 0 || r.Tasks[0].URL == "" {
			t.Errorf("%+v", r.Tasks[0])
		}
		r, err = b.Sync(t.Context(), r.ID)
		check("after publishing", err, "private/todo/v2 A/done/v1 theirs/todo/", 0)

		// A deleted task does not come back, and a request moves a task on.
		if r, err = b.DeleteTask(r.ID, r.Tasks[2].ID); err != nil {
			t.Fatal(err)
		}
		edit("private", func(x *Task) { x.State, x.Branch = "doing", "fix" })
		s.requests = []map[string]any{{number: 9, "title": "Fix", "state": open, "source_branch": "fix",
			"head": map[string]any{"ref": "fix", "repo": map[string]any{"id": 1}}, "base": map[string]any{"repo": map[string]any{"id": 1}}}}
		r, err = b.Sync(t.Context(), r.ID)
		check("the last", err, "private/review/v2 A/done/v1", 0)
	}
}
