package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"

	"go-workspace/app/internal/guest"
)

// forge is the place of a repository on GitHub or GitLab. The app uses the
// login of the user's gh or glab program and never sees a token.
type forge struct {
	host, repo string
	gitlab     bool
}

func forgeOf(address string) (forge, error) {
	host, repo := parseRemote(address)
	f := forge{host, repo, host == "gitlab.com" || strings.HasPrefix(host, "gitlab.")}
	if repo == "" || !f.gitlab && host != "github.com" {
		return forge{}, errors.New("this works for projects on GitHub and GitLab")
	}
	return f, nil
}

func (f forge) name() string {
	if f.gitlab {
		return "GitLab"
	}
	return "GitHub"
}

func (f forge) path(rest string) string {
	if f.gitlab {
		return "projects/" + url.PathEscape(f.repo) + "/" + rest
	}
	return "repos/" + f.repo + "/" + rest
}

func callForge(ctx context.Context, f forge, method, path string, body any) ([]byte, error) {
	tool := "gh"
	if f.gitlab {
		tool = "glab"
	}
	exe := findTool(tool)
	if exe == "" {
		return nil, fmt.Errorf("install %s and sign in: brew install %s, then %s auth login", tool, tool, tool)
	}
	args := []string{"api", "--hostname", f.host, "-X", method, path}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		cmd.Args = append(cmd.Args, "-H", "Content-Type: application/json", "--input", "-")
		cmd.Stdin = bytes.NewReader(b)
	}
	cmd.Dir = "/"
	stderr := &guest.Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %s", f.name(), strings.TrimPrefix(guest.Explain(stderr.String()), tool+": "))
	}
	return out, nil
}

// issueState is what is kept the same in a task and its issue.
type issueState struct {
	Title     string `json:"title"`
	Closed    bool   `json:"closed"`
	Milestone string `json:"milestone,omitempty"`
}

type issue struct {
	issueState
	number int
	url    string
	due    string // of the milestone
}

// remoteIssue has the fields of both services.
type remoteIssue struct {
	Number, IID  int
	Title, State string
	HTMLURL      string `json:"html_url"`
	WebURL       string `json:"web_url"`
	PullRequest  any    `json:"pull_request"`
	Milestone    *remoteMilestone
	MovedToID    int `json:"moved_to_id"`
}

type remoteMilestone struct {
	Number, ID int
	Title      string
	DueOn      string `json:"due_on"`
	DueDate    string `json:"due_date"`
}

func (r remoteIssue) issue() issue {
	i := issue{issueState: issueState{Title: r.Title, Closed: r.State == "closed"}, number: max(r.Number, r.IID)}
	for _, u := range []string{r.HTMLURL, r.WebURL} {
		if strings.HasPrefix(u, "https://") {
			i.url = u
		}
	}
	if m := r.Milestone; m != nil {
		i.Milestone = strings.TrimSpace(m.Title)
		i.due, _, _ = strings.Cut(m.DueOn+m.DueDate, "T")
		if _, err := time.Parse(time.DateOnly, i.due); err != nil {
			i.due = ""
		}
	}
	return i
}

const pageSize, maxPages = 100, 10

// all reads the pages of a list.
func all[T any](ctx context.Context, b *Board, f forge, path string) ([]T, error) {
	var list []T
	for page := 1; page <= maxPages; page++ {
		out, err := b.call(ctx, f, "GET", f.path(fmt.Sprintf("%s&per_page=%d&page=%d", path, pageSize, page)), nil)
		if err != nil {
			return nil, err
		}
		var part []T
		if err := json.Unmarshal(out, &part); err != nil {
			return nil, err
		}
		list = append(list, part...)
		if len(part) < pageSize {
			break
		}
	}
	return list, nil
}

// issues gets the open issues, and those of linked tasks that are closed.
func (b *Board) issues(ctx context.Context, f forge, linked []int) ([]issue, error) {
	open := "open"
	if f.gitlab {
		open = "opened"
	}
	remote, err := all[remoteIssue](ctx, b, f, "issues?state="+open)
	if err != nil {
		return nil, err
	}
	list := []issue{}
	for _, r := range remote {
		if r.PullRequest == nil {
			list = append(list, r.issue())
		}
	}
	for _, n := range linked {
		if slices.ContainsFunc(list, func(i issue) bool { return i.number == n }) {
			continue
		}
		out, err := b.call(ctx, f, "GET", f.path(fmt.Sprintf("issues/%d", n)), nil)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var r remoteIssue
		if err == nil && json.Unmarshal(out, &r) == nil && r.issue().number == n {
			list = append(list, r.issue()) // one that was deleted or moved is left alone
		}
	}
	return list, nil
}

func (r *Repository) state(t Task) issueState {
	s := issueState{Title: t.Title, Closed: t.State == "done"}
	if i := slices.IndexFunc(r.Milestones, func(m Milestone) bool { return m.ID == t.Milestone }); i >= 0 {
		s.Milestone = r.Milestones[i].Name
	}
	return s
}

// milestone finds or adds a milestone by its name.
func (r *Repository) milestone(name, due string) int {
	if name == "" {
		return 0
	}
	for _, m := range r.Milestones {
		if strings.EqualFold(m.Name, name) {
			return m.ID
		}
	}
	r.LastID++
	r.Milestones = append(r.Milestones, Milestone{ID: r.LastID, Name: name, Due: due})
	return r.LastID
}

// merge takes over what has changed on the server since the last sync. It
// returns the linked tasks with changes for the server. If both sides changed
// the same thing, the server wins.
func (r *Repository) merge(issues []issue) (send []Task) {
	for _, s := range issues {
		i := slices.IndexFunc(r.Tasks, func(t Task) bool { return t.Issue == s.number })
		if i < 0 {
			if s.Closed || slices.Contains(r.Ignored, s.number) {
				continue
			}
			r.LastID++
			state := s.issueState
			r.Tasks = append(r.Tasks, Task{ID: r.LastID, Title: s.Title, State: taskStates[0], Milestone: r.milestone(s.Milestone, s.due),
				Issue: s.number, URL: s.url, Synced: &state})
			continue
		}
		t := &r.Tasks[i]
		if t.Synced == nil {
			t.Synced = &issueState{}
		}
		old := *t.Synced
		if s.Title != old.Title {
			t.Title = s.Title
		}
		if s.Closed != old.Closed {
			t.State = taskStates[0]
			if s.Closed {
				t.State = "done"
			}
		}
		if !strings.EqualFold(s.Milestone, old.Milestone) {
			t.Milestone = r.milestone(s.Milestone, s.due)
		}
		state := s.issueState
		t.Synced, t.URL = &state, s.url
		if mine := r.state(*t); mine.Title != state.Title || mine.Closed != state.Closed || !strings.EqualFold(mine.Milestone, state.Milestone) {
			send = append(send, *t)
		}
	}
	return send
}

// Sync brings the tasks and the issues of the server to the same state. Tasks
// without an issue stay on this Mac.
func (b *Board) Sync(ctx context.Context, id string) (Repository, error) {
	b.syncing.Lock()
	defer b.syncing.Unlock()
	r, err := b.get(id)
	if err != nil {
		return r, err
	}
	f, err := forgeOf(r.Address)
	if err != nil {
		return r, err
	}
	linked := []int{}
	for _, t := range r.Tasks {
		if t.Issue != 0 {
			linked = append(linked, t.Issue)
		}
	}
	issues, err := b.issues(ctx, f, linked)
	if err != nil {
		return r, err
	}
	requests, err := b.Requests(ctx, id)
	if err != nil {
		return r, err
	}
	var send []Task
	r, err = b.change(id, func(r *Repository) error {
		send = r.merge(issues)
		for i := range r.Tasks {
			t := &r.Tasks[i]
			if t.State == "doing" && t.Branch != "" && slices.ContainsFunc(requests, func(q Request) bool { return q.Branch == t.Branch && !q.Fork }) {
				t.State = "review"
			}
		}
		r.Synced = time.Now().UTC().Format(time.RFC3339)
		return nil
	})
	if err != nil {
		return r, err
	}
	var failed error
	for _, t := range send {
		mine := r.state(t)
		body, err := b.fields(ctx, f, r, t)
		if err == nil {
			switch {
			case f.gitlab && mine.Closed != t.Synced.Closed:
				body["state_event"] = map[bool]string{true: "close", false: "reopen"}[mine.Closed]
			case !f.gitlab:
				body["state"] = map[bool]string{true: "closed", false: "open"}[mine.Closed]
			}
			method := "PATCH"
			if f.gitlab {
				method = "PUT"
			}
			_, err = b.call(ctx, f, method, f.path(fmt.Sprintf("issues/%d", t.Issue)), body)
		}
		if err != nil {
			failed = err // it stays different, so the next sync tries again
			continue
		}
		if r, err = b.change(id, func(r *Repository) error {
			if i := r.task(t.ID); i >= 0 {
				r.Tasks[i].Synced = &mine
			}
			return nil
		}); err != nil {
			return r, err
		}
	}
	if failed != nil {
		return r, fmt.Errorf("the issues were loaded, but your changes could not be sent: %w", failed)
	}
	return r, nil
}

// fields are the title and the milestone of an issue. A milestone that the
// server does not have is created.
func (b *Board) fields(ctx context.Context, f forge, r Repository, t Task) (map[string]any, error) {
	mine := r.state(t)
	key := "milestone"
	body := map[string]any{"title": mine.Title}
	if f.gitlab {
		key = "milestone_id"
	}
	if mine.Milestone == "" {
		if t.Synced != nil && t.Synced.Milestone != "" {
			body[key] = nil
			if f.gitlab {
				body[key] = 0
			}
		}
		return body, nil
	}
	known := "milestones?state=all"
	if f.gitlab {
		known = "milestones?include_ancestors=true"
	}
	list, err := all[remoteMilestone](ctx, b, f, known)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(m remoteMilestone) bool { return strings.EqualFold(m.Title, mine.Milestone) })
	if i < 0 {
		m := map[string]any{"title": mine.Milestone}
		if due := r.Milestones[slices.IndexFunc(r.Milestones, func(m Milestone) bool { return m.ID == t.Milestone })].Due; due != "" {
			if f.gitlab {
				m["due_date"] = due
			} else {
				m["due_on"] = due + "T12:00:00Z"
			}
		}
		out, err := b.call(ctx, f, "POST", f.path("milestones"), m)
		if err != nil {
			return nil, err
		}
		var made remoteMilestone
		if err := json.Unmarshal(out, &made); err != nil {
			return nil, err
		}
		list, i = append(list, made), len(list)
	}
	if body[key] = list[i].Number; f.gitlab {
		body[key] = list[i].ID
	}
	return body, nil
}

// Publish creates an issue for a task, with its title, notes and milestone.
func (b *Board) Publish(ctx context.Context, id string, task int) (Repository, error) {
	b.syncing.Lock()
	defer b.syncing.Unlock()
	r, err := b.get(id)
	if err != nil {
		return r, err
	}
	f, err := forgeOf(r.Address)
	if err != nil {
		return r, err
	}
	i := r.task(task)
	if i < 0 {
		return r, errNoTask
	}
	t := r.Tasks[i]
	if t.Issue != 0 {
		return r, errors.New("this task has an issue already")
	}
	body, err := b.fields(ctx, f, r, t)
	if err != nil {
		return r, err
	}
	if body["body"] = t.Notes; f.gitlab {
		delete(body, "body")
		body["description"] = t.Notes
	}
	out, err := b.call(ctx, f, "POST", f.path("issues"), body)
	if err != nil {
		return r, err
	}
	var made remoteIssue
	if err := json.Unmarshal(out, &made); err != nil || made.issue().number == 0 {
		return r, fmt.Errorf("%s did not say which issue it created: %v", f.name(), err)
	}
	return b.change(id, func(r *Repository) error {
		if i := r.task(task); i >= 0 {
			state := made.issue().issueState
			r.Tasks[i].Issue, r.Tasks[i].URL, r.Tasks[i].Synced = made.issue().number, made.issue().url, &state
		}
		return nil
	})
}

// Request is an open pull or merge request.
type Request struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Branch string `json:"branch"`
	Fork   bool   `json:"fork"` // the branch is in another repository
	Draft  bool   `json:"draft"`
	Author string `json:"author"`
	URL    string `json:"url"`
	Ref    string `json:"ref"` // to fetch it from this repository
}

// Requests lists the open pull or merge requests.
func (b *Board) Requests(ctx context.Context, id string) ([]Request, error) {
	r, err := b.get(id)
	if err != nil {
		return nil, err
	}
	f, err := forgeOf(r.Address)
	if err != nil {
		return nil, err
	}
	type repository struct{ ID int }
	type remote struct {
		remoteIssue
		Draft  bool
		User   struct{ Login string }
		Author struct{ Username string }
		Head   struct {
			Ref  string
			Repo *repository
		}
		Base            struct{ Repo *repository }
		SourceBranch    string `json:"source_branch"`
		SourceProjectID int    `json:"source_project_id"`
		TargetProjectID int    `json:"target_project_id"`
	}
	path := "pulls?state=open"
	if f.gitlab {
		path = "merge_requests?state=opened"
	}
	list, err := all[remote](ctx, b, f, path)
	if err != nil {
		return nil, err
	}
	requests := []Request{}
	for _, p := range list {
		i := p.issue()
		q := Request{Number: i.number, Title: i.Title, URL: i.url, Draft: p.Draft, Branch: p.Head.Ref, Author: p.User.Login,
			Ref: fmt.Sprintf("refs/pull/%d/head", i.number), Fork: p.Head.Repo == nil || p.Base.Repo == nil || p.Head.Repo.ID != p.Base.Repo.ID}
		if f.gitlab {
			q.Branch, q.Author, q.Fork = p.SourceBranch, p.Author.Username, p.SourceProjectID != p.TargetProjectID
			q.Ref = fmt.Sprintf("refs/merge-requests/%d/head", i.number)
		}
		requests = append(requests, q)
	}
	return requests, nil
}

// SyncBranch brings a checkout and the branch on the server to the same
// commit, if that needs no merge. It never overwrites anything.
func (p *Projects) SyncBranch(ctx context.Context, workspace, name string) (Changes, error) {
	dir, err := guest.ProjectDir(name)
	if err != nil {
		return Changes{}, err
	}
	git := func(args ...string) ([]byte, error) {
		out, err := p.run(ctx, workspace, cloneTimeout, append([]string{"env", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes",
			"git", "-c", "safe.directory=*", "-C", dir}, args...)...)
		if err != nil && signIn(err.Error()) {
			err = errors.New("the server needs a sign-in: switch on your SSH keys in the workspace settings")
		}
		return out, err
	}
	branch, err := git("symbolic-ref", "--short", "HEAD")
	if err != nil {
		return Changes{}, errors.New("no branch is checked out")
	}
	b := strings.TrimSpace(string(branch))
	if _, err := git("fetch", "-q", "--prune", "origin"); err != nil {
		return Changes{}, err
	}
	s, err := p.Changes(ctx, workspace, name)
	if err != nil {
		return s, err
	}
	switch {
	case s.Upstream == "":
		_, err = git("push", "-q", "-u", "origin", "refs/heads/"+b)
	case s.Ahead > 0 && s.Behind > 0:
		return s, fmt.Errorf("both sides have new commits: run git pull --rebase in a shell of %s", name)
	case s.Behind > 0:
		_, err = git("merge", "-q", "--ff-only", "@{upstream}")
	case s.Ahead > 0:
		_, err = git("-c", "push.default=upstream", "push", "-q", "origin")
	}
	if err != nil {
		return s, err
	}
	return p.Changes(ctx, workspace, name)
}
