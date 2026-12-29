// Package project has the git projects in the workspaces, and the board with
// repositories, tasks and milestones.
package project

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-workspace/app/internal/guest"
)

// Board has the user's repositories with their tasks and milestones. It is
// independent of workspaces, which come and go. It is in one file on this Mac,
// and the list of tasks without a repository is in a database beside it.
type Board struct {
	Projects *Projects
	file     string
	local    *localList

	mu   sync.Mutex
	list []Repository

	syncing sync.Mutex
	call    func(ctx context.Context, f forge, method, path string, body any) ([]byte, error)
}

// Repository is a project that work can start from.
type Repository struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Address    string      `json:"address"`
	Milestones []Milestone `json:"milestones"`
	Tasks      []Task      `json:"tasks"` // in the order of the board
	LastID     int         `json:"lastId"`
	Ignored    []int       `json:"ignored,omitempty"` // issues whose tasks were deleted
	Synced     string      `json:"synced,omitempty"`  // when, in RFC 3339
	Forge      string      `json:"forge"`             // GitHub, GitLab or empty
	Local      bool        `json:"local,omitempty"`   // the list without a repository
	Problem    string      `json:"problem,omitempty"` // why that cannot be read
}

type Milestone struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Due  string `json:"due,omitempty"` // YYYY-MM-DD
}

type Task struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Notes     string `json:"notes,omitempty"`
	State     string `json:"state"` // one of taskStates
	Milestone int    `json:"milestone,omitempty"`
	Branch    string `json:"branch,omitempty"`    // where it is worked on
	Workspace string `json:"workspace,omitempty"` // and in which workspace
	Issue     int    `json:"issue,omitempty"`     // the number of the issue that it is linked to
	URL       string `json:"url,omitempty"`
	// Synced is what the issue was like at the last sync.
	Synced *issueState `json:"synced,omitempty"`
}

var taskStates = []string{"todo", "doing", "review", "done"}

var (
	errNoRepository = errors.New("there is no such project")
	errNoTask       = errors.New("there is no such task")
)

func NewBoard(p *Projects, file string) (*Board, error) {
	b := &Board{Projects: p, file: file, call: callForge, local: &localList{file: filepath.Join(filepath.Dir(file), "tasks.db")}}
	text, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err == nil {
		err = json.Unmarshal(text, &b.list)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return b, nil
}

// change edits one repository and saves. If either fails, nothing changes.
func (b *Board) change(id string, edit func(*Repository) error) (Repository, error) {
	if id == LocalID {
		return b.local.change(edit)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	i := slices.IndexFunc(b.list, func(r Repository) bool { return r.ID == id })
	if i < 0 {
		return Repository{}, errNoRepository
	}
	r := b.list[i].clone()
	if err := edit(&r); err != nil {
		return Repository{}, err
	}
	list := slices.Clone(b.list)
	list[i] = r
	return r.clone(), b.save(list)
}

func (r Repository) clone() Repository {
	r.Milestones = append([]Milestone{}, r.Milestones...)
	r.Tasks = append([]Task{}, r.Tasks...)
	r.Ignored = slices.Clone(r.Ignored)
	r.Forge = ""
	if f, err := forgeOf(r.Address); err == nil {
		r.Forge = f.name()
	}
	return r
}

func (b *Board) save(list []Repository) error {
	text, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(b.file+".tmp", text, 0o600); err != nil {
		return err
	}
	if err := os.Rename(b.file+".tmp", b.file); err != nil {
		return err
	}
	b.list = list
	return nil
}

func (b *Board) get(id string) (Repository, error) {
	if id == LocalID {
		return b.local.change(nil)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.list {
		if r.ID == id {
			return r.clone(), nil
		}
	}
	return Repository{}, errNoRepository
}

// List returns the local tasks and all projects.
func (b *Board) List() []Repository {
	return append([]Repository{b.local.list()}, b.Repositories()...)
}

// Repositories returns all projects that are repositories.
func (b *Board) Repositories() []Repository {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := []Repository{}
	for _, r := range b.list {
		list = append(list, r.clone())
	}
	return list
}

// sameRepository is equal for all addresses of one repository.
func sameRepository(address string) string {
	host, repo := parseRemote(address)
	if repo == "" {
		return address
	}
	return strings.ToLower(host + "/" + repo)
}

// Add adds a project. The one that is there already is returned as it is.
func (b *Board) Add(address string) (Repository, error) {
	source, name, err := cloneSource(address)
	if err != nil {
		return Repository{}, err
	}
	if guest.HasPassword(source) {
		return Repository{}, errors.New("leave the password or token out of the address")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.list {
		if sameRepository(r.Address) == sameRepository(source) {
			return r.clone(), nil
		}
	}
	r := Repository{ID: name, Name: name, Address: source}
	for n := 2; slices.ContainsFunc(b.list, func(o Repository) bool { return o.ID == r.ID }); n++ {
		r.ID = fmt.Sprintf("%s-%d", name, n)
	}
	return r.clone(), b.save(append(slices.Clone(b.list), r))
}

// Remove forgets a project with its tasks. Clones in workspaces stay.
func (b *Board) Remove(id string) error {
	if id == LocalID {
		return errors.New("the local tasks are always there: delete single ones instead")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	list := slices.DeleteFunc(slices.Clone(b.list), func(r Repository) bool { return r.ID == id })
	if len(list) == len(b.list) {
		return errNoRepository
	}
	return b.save(list)
}

// SaveTask changes a task, or adds it at the top of its column if its ID is 0.
func (b *Board) SaveTask(id string, t Task) (Repository, error) {
	t.Title = strings.TrimSpace(t.Title)
	if t.Title == "" || len(t.Title) > 300 || len(t.Notes) > 20000 {
		return Repository{}, errors.New("enter a title of at most 300 characters")
	}
	t.State = cmp.Or(t.State, taskStates[0])
	if !slices.Contains(taskStates, t.State) {
		return Repository{}, errors.New("unknown state")
	}
	return b.change(id, func(r *Repository) error {
		if t.Milestone != 0 && !slices.ContainsFunc(r.Milestones, func(m Milestone) bool { return m.ID == t.Milestone }) {
			return errors.New("there is no such milestone")
		}
		if t.ID == 0 {
			r.LastID++
			t.ID, t.Issue, t.URL, t.Synced = r.LastID, 0, "", nil
			r.Tasks = slices.Insert(r.Tasks, 0, t)
			return nil
		}
		i := r.task(t.ID)
		if i < 0 {
			return errNoTask
		}
		t.Issue, t.URL, t.Synced = r.Tasks[i].Issue, r.Tasks[i].URL, r.Tasks[i].Synced
		r.Tasks[i] = t
		return nil
	})
}

func (r *Repository) task(id int) int {
	return slices.IndexFunc(r.Tasks, func(t Task) bool { return t.ID == id })
}

// MoveTask puts a task in a column, before another task or, if that is 0, at
// the end.
func (b *Board) MoveTask(id string, task int, state string, before int) (Repository, error) {
	if !slices.Contains(taskStates, state) {
		return Repository{}, errors.New("unknown state")
	}
	return b.change(id, func(r *Repository) error {
		i := r.task(task)
		if i < 0 {
			return errNoTask
		}
		if task == before {
			return nil
		}
		t := r.Tasks[i]
		t.State = state
		r.Tasks = slices.Delete(r.Tasks, i, i+1)
		at := r.task(before)
		if at < 0 {
			at = len(r.Tasks)
		}
		r.Tasks = slices.Insert(r.Tasks, at, t)
		return nil
	})
}

// DeleteTask deletes a task. Its issue stays as it is on the server.
func (b *Board) DeleteTask(id string, task int) (Repository, error) {
	return b.change(id, func(r *Repository) error {
		i := r.task(task)
		if i < 0 {
			return errNoTask
		}
		if n := r.Tasks[i].Issue; n != 0 {
			r.Ignored = append(r.Ignored, n)
		}
		r.Tasks = slices.Delete(r.Tasks, i, i+1)
		return nil
	})
}

// SaveMilestone changes a milestone, or adds it if its ID is 0.
func (b *Board) SaveMilestone(id string, m Milestone) (Repository, error) {
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" || len(m.Name) > 100 {
		return Repository{}, errors.New("enter a name of at most 100 characters")
	}
	if _, err := time.Parse(time.DateOnly, m.Due); m.Due != "" && err != nil {
		return Repository{}, errors.New("enter a date, or none")
	}
	return b.change(id, func(r *Repository) error {
		if slices.ContainsFunc(r.Milestones, func(o Milestone) bool { return o.ID != m.ID && strings.EqualFold(o.Name, m.Name) }) {
			return errors.New("there is a milestone with this name")
		}
		if m.ID == 0 {
			r.LastID++
			m.ID = r.LastID
			r.Milestones = append(r.Milestones, m)
			return nil
		}
		i := slices.IndexFunc(r.Milestones, func(o Milestone) bool { return o.ID == m.ID })
		if i < 0 {
			return errors.New("there is no such milestone")
		}
		r.Milestones[i] = m
		return nil
	})
}

// DeleteMilestone deletes a milestone. Its tasks stay.
func (b *Board) DeleteMilestone(id string, milestone int) (Repository, error) {
	return b.change(id, func(r *Repository) error {
		r.Milestones = slices.DeleteFunc(r.Milestones, func(m Milestone) bool { return m.ID == milestone })
		for i := range r.Tasks {
			if r.Tasks[i].Milestone == milestone {
				r.Tasks[i].Milestone = 0
			}
		}
		return nil
	})
}

// Refs are the branches of a repository, the default one first.
type Refs struct {
	Default  string   `json:"default"`
	Branches []string `json:"branches"`
}

// Branches asks the server, so it needs no workspace. git runs on the Mac with
// the user's login, but in no repository, whose settings could name commands.
func (b *Board) Branches(ctx context.Context, id string) (Refs, error) {
	r, err := b.get(id)
	if err != nil {
		return Refs{}, err
	}
	if r.Local {
		return Refs{}, errors.New("the local tasks have no repository")
	}
	refs, err := lsRemote(ctx, r.Address)
	if other := otherAddress(r.Address); err != nil && other != "" {
		if refs, err := lsRemote(ctx, other); err == nil {
			return refs, nil
		}
	}
	return refs, err
}

func lsRemote(ctx context.Context, address string) (Refs, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--symref", "--", address, "HEAD", "refs/heads/*")
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes", "GIT_ALLOW_PROTOCOL=https:http:ssh")
	stderr := &guest.Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		if signIn(stderr.String()) {
			return Refs{}, errors.New("this repository needs a sign-in, or does not exist")
		}
		return Refs{}, errors.New(strings.TrimPrefix(guest.Explain(stderr.String()), "fatal: "))
	}
	return parseRefs(string(out)), nil
}

func parseRefs(out string) Refs {
	refs := Refs{Branches: []string{}}
	for line := range strings.Lines(out) {
		left, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if head, is := strings.CutPrefix(left, "ref: refs/heads/"); ok && is && name == "HEAD" {
			refs.Default = head
		} else if branch, is := strings.CutPrefix(name, "refs/heads/"); is {
			refs.Branches = append(refs.Branches, branch)
		}
	}
	if i := slices.Index(refs.Branches, refs.Default); i > 0 {
		refs.Branches = slices.Insert(slices.Delete(refs.Branches, i, i+1), 0, refs.Default)
	}
	return refs
}

// Checkout is a clone or worktree of a repository in a running workspace.
type Checkout struct {
	Workspace string `json:"workspace"`
	Project   string `json:"project"`
	Branch    string `json:"branch"`
	Address   string `json:"address"`
	Files     int    `json:"files"`     // changed and not committed
	Published bool   `json:"published"` // the branch is on the server
	Ahead     int    `json:"ahead"`
	Behind    int    `json:"behind"`
}

// Checkouts looks into the running workspaces. It lists the clones of all
// repositories, so that those not on the board yet can be added.
func (b *Board) Checkouts(ctx context.Context) []Checkout {
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := []Checkout{}
	for _, w := range b.Projects.Workspaces.List() {
		if s, err := b.Projects.Workspaces.Status(w.ID); err != nil || s.State != "running" {
			continue
		}
		wg.Go(func() {
			list, err := b.Projects.List(ctx, w.ID)
			if err != nil {
				return
			}
			for _, p := range list {
				if p.Branch == "" {
					continue
				}
				remote, err := b.Projects.git(ctx, w.ID, p.Name, "remote", "get-url", "origin")
				address := strings.TrimSpace(string(remote))
				if err != nil || guest.HasPassword(address) {
					continue
				}
				c := Checkout{Workspace: w.ID, Project: p.Name, Branch: p.Branch, Address: address}
				if s, err := b.Projects.Changes(ctx, w.ID, p.Name); err == nil {
					c.Files, c.Published, c.Ahead, c.Behind = len(s.Files), s.Upstream != "", s.Ahead, s.Behind
				}
				mu.Lock()
				found = append(found, c)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	slices.SortFunc(found, func(a, b Checkout) int {
		return cmp.Or(cmp.Compare(a.Workspace, b.Workspace), cmp.Compare(a.Project, b.Project))
	})
	for i := range found {
		found[i].Address = sameRepository(found[i].Address)
	}
	return found
}

var requestRef = regexp.MustCompile(`^refs/(pull|merge-requests)/[1-9][0-9]{0,9}/head$`)

// Open opens a branch of a repository in a running workspace: it clones the
// repository there, or adds a worktree to the clone that is there. A branch
// that does not exist yet starts from base, which is a branch or the ref of a
// pull request. A branch that is open already is returned.
func (p *Projects) Open(ctx context.Context, workspace, address, branch, base string) (Project, error) {
	source, name, err := cloneSource(address)
	if err != nil {
		return Project{}, err
	}
	branch, base = strings.TrimSpace(branch), strings.TrimSpace(base)
	for _, b := range []string{branch, base} {
		if strings.HasPrefix(b, "-") || strings.ContainsAny(b, " \t\n:^~?*[\\") {
			return Project{}, errors.New("this is not a valid name for a branch")
		}
	}
	list, err := p.List(ctx, workspace)
	if err != nil {
		return Project{}, err
	}
	fresh := !slices.ContainsFunc(list, func(q Project) bool { return q.Name == name })
	if fresh {
		if _, err := p.Clone(ctx, workspace, source); err != nil {
			return Project{}, err
		}
		list = append(list, Project{Name: name})
	} else {
		remote, err := p.git(ctx, workspace, name, "remote", "get-url", "origin")
		if err != nil || sameRepository(strings.TrimSpace(string(remote))) != sameRepository(source) {
			return Project{}, fmt.Errorf("this workspace has another project named %s: choose another workspace", name)
		}
	}
	for i, q := range list {
		if q.Name != name && q.Repo != name {
			continue
		}
		if i == len(list)-1 && fresh {
			current, err := p.git(ctx, workspace, name, "symbolic-ref", "--short", "HEAD")
			if err == nil {
				q.Branch = strings.TrimSpace(string(current))
			}
		}
		if branch == "" && q.Name == name || branch != "" && q.Branch == branch {
			return q, nil
		}
	}
	if _, err := p.git(ctx, workspace, name, "check-ref-format", "refs/heads/"+branch); err != nil {
		return Project{}, errors.New("this is not a valid name for a branch")
	}
	git := func(args ...string) error {
		_, err := p.run(ctx, workspace, cloneTimeout, append([]string{"env", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes",
			"git", "-c", "safe.directory=*", "-C", guest.ProjectsInGuest + "/" + name}, args...)...)
		return err
	}
	from := ""
	if requestRef.MatchString(base) {
		from = "refs/remotes/origin/pr/" + strings.Split(base, "/")[2]
		if err := git("fetch", "-q", "origin", "+"+base+":"+from); err != nil {
			return Project{}, err
		}
	} else if !fresh {
		if err := git("fetch", "-q", "origin"); err != nil {
			return Project{}, fmt.Errorf("the newest branches could not be loaded: %w", err)
		}
	}
	known, err := p.Branches(ctx, workspace, name)
	if err != nil {
		return Project{}, err
	}
	exists := slices.Contains(known, branch)
	if !exists && from == "" && base != "" {
		if from = "refs/remotes/origin/" + base; !slices.Contains(known, base) {
			return Project{}, fmt.Errorf("there is no branch %s to start from", base)
		}
	}
	start := []string{}
	if from != "" {
		start = append(start, from)
	}
	if fresh {
		args := []string{"switch", "-q", branch}
		if !exists {
			args = append([]string{"switch", "-q", "--no-track", "-c", branch}, start...)
		}
		return Project{Name: name, Branch: branch}, git(args...)
	}
	folder := worktreeName(name, branch)
	dir, err := guest.ProjectDir(folder)
	if err != nil {
		return Project{}, err
	}
	args := []string{"worktree", "add", "-q", "--", dir, branch}
	if !exists {
		args = append([]string{"worktree", "add", "-q", "--no-track", "-b", branch, "--", dir}, start...)
	}
	return Project{Name: folder, Branch: branch, Repo: name}, git(args...)
}

// branchFor proposes the name of a branch for a task.
func branchFor(t Task) string {
	words := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(t.Title), "-"), "-")
	if len(words) > 40 {
		words = strings.Trim(words[:40], "-")
	}
	if t.Issue != 0 {
		return strings.Trim(strconv.Itoa(t.Issue)+"-"+words, "-")
	}
	return cmp.Or(words, "task-"+strconv.Itoa(t.ID))
}

// BranchFor proposes the name of a branch for a task.
func (b *Board) BranchFor(id string, task int) (string, error) {
	r, err := b.get(id)
	if err != nil {
		return "", err
	}
	i := r.task(task)
	if i < 0 {
		return "", errNoTask
	}
	return cmp.Or(r.Tasks[i].Branch, branchFor(r.Tasks[i])), nil
}
