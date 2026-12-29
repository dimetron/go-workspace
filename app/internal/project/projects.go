package project

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go-workspace/app/internal/files"
	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/workspace"
)

// Projects are git clones in the guest, one folder each in /projects, which is
// a volume. Everything about them happens in the guest: a repository can name
// commands to run in its configuration, so git never touches one on the Mac.
type Projects struct{ Workspaces *workspace.Workspaces }

// Project is one clone, or a worktree of one: another branch of the same
// repository, checked out in a folder of its own.
type Project struct {
	Name   string `json:"name"`
	Branch string `json:"branch"` // empty if it is not a git repository
	Repo   string `json:"repo"`   // the project that a worktree belongs to
}

const (
	maxText      = 1 << 20 // the most that is shown of a file or diff
	cloneTimeout = 15 * time.Minute
)

// run executes a command in the guest and returns its output, also on errors.
func (p *Projects) run(ctx context.Context, workspace string, timeout time.Duration, argv ...string) ([]byte, error) {
	return p.feed(ctx, workspace, nil, timeout, argv...)
}

// feed is run for a command that reads from in.
func (p *Projects) feed(ctx context.Context, workspace string, in io.Reader, timeout time.Duration, argv ...string) ([]byte, error) {
	g, err := p.Workspaces.Guest(workspace)
	if err != nil {
		return nil, err
	}
	proc := g.Current()
	if proc == nil {
		return nil, errors.New("the guest is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := g.Command(ctx, proc, argv...)
	if in != nil {
		cmd.Args = append(cmd.Args[:2], append([]string{"-i"}, cmd.Args[2:]...)...) // exec -i
		cmd.Stdin = in
	}
	stderr := &guest.Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errors.New("this took too long")
	}
	if err != nil {
		return out, errors.New(strings.TrimPrefix(guest.Explain(stderr.String()), "fatal: "))
	}
	return out, nil
}

// bash runs a script with arguments $1, $2 and so on.
func (p *Projects) bash(ctx context.Context, workspace, script string, args ...string) ([]byte, error) {
	return p.run(ctx, workspace, guest.CommandTimeout, append([]string{"bash", "-c", script, "bash"}, args...)...)
}

// List returns all clones, also those that were made in a shell.
func (p *Projects) List(ctx context.Context, workspace string) ([]Project, error) {
	out, err := p.bash(ctx, workspace, `shopt -s nullglob
		for d in "$1"/*/; do
			b= r=; [ -e "$d/.git" ] && b=$(git -c safe.directory='*' -C "$d" symbolic-ref -q --short HEAD || echo detached)
			[ -f "$d/.git" ] && r=$(git -c safe.directory='*' -C "$d" rev-parse --path-format=absolute --git-common-dir)
			printf '%s\0%s\0%s\0' "$(basename "$d")" "$b" "$r"
		done`, guest.ProjectsInGuest)
	if err != nil {
		return nil, err
	}
	return parseProjects(string(out)), nil
}

func parseProjects(out string) []Project {
	projects := []Project{}
	f := strings.Split(out, "\x00")
	for i := 0; i+2 < len(f); i += 3 {
		if !guest.ProjectName.MatchString(f[i]) { // such as lost+found
			continue
		}
		p := Project{Name: f[i], Branch: f[i+1]}
		// The repository of a worktree is at /projects/REPO/.git.
		if dir, ok := strings.CutSuffix(f[i+2], "/.git"); ok && path.Dir(dir) == guest.ProjectsInGuest && path.Base(dir) != p.Name {
			p.Repo = path.Base(dir)
		}
		projects = append(projects, p)
	}
	return projects
}

// Branches lists the branches of a project, to choose one for a worktree.
func (p *Projects) Branches(ctx context.Context, workspace, name string) ([]string, error) {
	out, err := p.git(ctx, workspace, name, "for-each-ref", "--format=%(refname)", "--sort=-committerdate", "refs/heads", "refs/remotes/origin")
	if err != nil {
		return nil, err
	}
	branches := []string{}
	for ref := range strings.Lines(string(out)) {
		ref = strings.TrimSpace(ref)
		b := strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/origin/")
		if b != "HEAD" && !slices.Contains(branches, b) {
			branches = append(branches, b)
		}
	}
	return branches, nil
}

// AddWorktree checks out a branch of a project in a new folder beside it. A
// branch that does not exist yet starts from the project's current commit.
func (p *Projects) AddWorktree(ctx context.Context, workspace, name, branch string) (Project, error) {
	branch = strings.TrimSpace(branch)
	folder := worktreeName(name, branch)
	dir, err := guest.ProjectDir(folder)
	if err != nil {
		return Project{}, err
	}
	if _, err := p.git(ctx, workspace, name, "check-ref-format", "refs/heads/"+branch); err != nil || branch == "" || branch[0] == '-' {
		return Project{}, errors.New("this is not a valid name for a branch")
	}
	known, err := p.Branches(ctx, workspace, name)
	if err != nil {
		return Project{}, err
	}
	args := []string{"-C", path.Join(guest.ProjectsInGuest, name), "worktree", "add"}
	if slices.Contains(known, branch) {
		args = append(args, "--", dir, branch) // git tracks origin's branch if there is no local one
	} else {
		args = append(args, "-b", branch, "--", dir)
	}
	if _, err := p.run(ctx, workspace, cloneTimeout, append([]string{"git", "-c", "safe.directory=*"}, args...)...); err != nil {
		return Project{}, err
	}
	return Project{Name: folder, Branch: branch, Repo: name}, nil
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func worktreeName(repo, branch string) string {
	return repo + "--" + notInName.ReplaceAllString(branch, "-")
}

var scpAddress = regexp.MustCompile(`^git@([\w.-]+):([\w./-]+)$`)

var webAddressOf = regexp.MustCompile(`^https://([\w.-]+)/([\w./-]+)$`)

// otherAddress changes between git@github.com:owner/name and
// https://github.com/owner/name.
func otherAddress(source string) string {
	if m := scpAddress.FindStringSubmatch(source); m != nil {
		return "https://" + m[1] + "/" + m[2]
	}
	if m := webAddressOf.FindStringSubmatch(source); m != nil {
		return "git@" + m[1] + ":" + m[2]
	}
	return ""
}

// cloneSource turns what a person types into a URL and a project name.
func cloneSource(s string) (source, name string, err error) {
	s = strings.TrimSpace(s)
	if regexp.MustCompile(`^[\w-]+/[\w.-]+$`).MatchString(s) {
		s = "https://github.com/" + s
	}
	s = strings.TrimSuffix(s, "/")
	name = strings.TrimSuffix(s[strings.LastIndexAny(s, "/:")+1:], ".git")
	known := strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "ssh://") ||
		regexp.MustCompile(`^[\w.-]+@[\w.-]+:`).MatchString(s)
	if !known || !guest.ProjectName.MatchString(name) {
		return "", "", errors.New("enter a repository, such as owner/name or https://example.com/owner/name")
	}
	return s, name, nil
}

// Clone copies a repository into the guest.
func (p *Projects) Clone(ctx context.Context, workspace, address string) (Project, error) {
	source, name, err := cloneSource(address)
	if err != nil {
		return Project{}, err
	}
	dir, err := guest.ProjectDir(name)
	if err != nil {
		return Project{}, err
	}
	clone := func(source string) error {
		_, err := p.run(ctx, workspace, cloneTimeout, "env", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes", "git", "clone", "-q", "--", source, dir)
		return err
	}
	err = clone(source)
	if err != nil && ctx.Err() == nil {
		// A public repository needs no SSH key, and a private one no password.
		if other := otherAddress(source); other != "" && clone(other) == nil {
			return Project{Name: name}, nil
		}
	}
	if err != nil {
		if signIn(err.Error()) {
			return Project{}, errors.New("this repository needs a sign-in, or does not exist")
		}
		return Project{}, err
	}
	return Project{Name: name}, nil
}

// signIn finds out from what git says whether it was not let in.
func signIn(message string) bool {
	return strings.Contains(message, "could not read Username") || strings.Contains(message, "Could not read from remote") ||
		strings.Contains(message, "correct access rights") || strings.Contains(message, "and the repository exists")
}

// Remove deletes a project, with everything in it that was not pushed. The
// commits of a worktree stay in its repository.
func (p *Projects) Remove(ctx context.Context, workspace, name string) error {
	dir, err := guest.ProjectDir(name)
	if err != nil {
		return err
	}
	list, err := p.List(ctx, workspace)
	if err != nil {
		return err
	}
	for _, q := range list {
		if q.Repo == name {
			return errors.New("delete the worktrees of " + name + " first")
		}
		if q.Name == name && q.Repo != "" {
			_, err = p.run(ctx, workspace, time.Minute, "git", "-c", "safe.directory=*", "-C", path.Join(guest.ProjectsInGuest, q.Repo),
				"worktree", "remove", "--force", "--", dir)
			return err
		}
	}
	_, err = p.run(ctx, workspace, time.Minute, "rm", "-rf", "--", dir)
	return err
}

// Entry is one file or folder.
type Entry = files.Entry

// inGuest is the full path of a file of a project. Without a project it is one
// of the home folder, or anywhere if it is a full path already.
func inGuest(name, file string) (string, error) {
	if name == "" {
		if path.IsAbs(file) {
			return path.Clean(file), nil
		}
		return path.Join(guest.Workdir(""), file), nil
	}
	root, err := guest.ProjectDir(name)
	return path.Join(root, file), err
}

// Files lists a folder of a project, folders first.
func (p *Projects) Files(ctx context.Context, workspace, name, dir string) ([]Entry, error) {
	full, err := inGuest(name, dir)
	if err != nil {
		return nil, err
	}
	out, err := p.bash(ctx, workspace, `cd -- "$1" || exit; shopt -s nullglob dotglob
		for f in *; do [ -d "$f" ] && printf '%s/\0' "$f" || printf '%s\0' "$f"; done`, full)
	if err != nil {
		return nil, err
	}
	return parseFiles(string(out)), nil
}

func parseFiles(out string) []Entry {
	entries := []Entry{}
	for f := range strings.SplitSeq(out, "\x00") {
		if n, dir := strings.CutSuffix(f, "/"); n != "" && n != ".git" {
			entries = append(entries, Entry{Name: n, Dir: dir})
		}
	}
	files.Sort(entries)
	return entries
}

// maxNames is how many files Names lists, so that the page stays fast.
const maxNames = 20000

// Names lists all files of a project, to find one by its name. Of a repository
// it leaves out what git ignores.
func (p *Projects) Names(ctx context.Context, workspace, name string) ([]string, error) {
	root, err := guest.ProjectDir(name)
	if err != nil {
		return nil, err
	}
	out, err := p.bash(ctx, workspace, `cd -- "$1" || exit
		{ git -c safe.directory='*' ls-files -zco --exclude-standard 2>/dev/null ||
			find . \( -name .git -o -name node_modules \) -prune -o -type f -print0 | sed -z 's|^\./||'; } | head -zn "$2"`,
		root, strconv.Itoa(maxNames))
	if err != nil {
		return nil, err
	}
	names := []string{}
	for f := range strings.SplitSeq(string(out), "\x00") {
		if f != "" {
			names = append(names, f)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil // one with a conflict is there more than once
}

// bytes returns at most max+1 bytes of a file.
func (p *Projects) bytes(ctx context.Context, workspace, name, file string, most int) ([]byte, error) {
	full, err := inGuest(name, file)
	if err != nil {
		return nil, err
	}
	return p.bash(ctx, workspace, `[ -f "$1" ] || { echo "this is not a regular file" >&2; exit 1; }; head -c "$2" -- "$1"`,
		full, strconv.Itoa(most+1))
}

// Read returns the text of a file.
func (p *Projects) Read(ctx context.Context, workspace, name, file string) (string, error) {
	t, err := p.Load(ctx, workspace, name, file)
	return t.Text, err
}

// Load returns a file to edit.
func (p *Projects) Load(ctx context.Context, workspace, name, file string) (files.Text, error) {
	b, err := p.bytes(ctx, workspace, name, file, files.MaxText)
	if err != nil {
		return files.Text{}, err
	}
	return files.NewText(b)
}

// Bytes returns a file to view.
func (p *Projects) Bytes(ctx context.Context, workspace, name, file string) ([]byte, error) {
	b, err := p.bytes(ctx, workspace, name, file, files.MaxView)
	if err == nil && len(b) > files.MaxView {
		err = errors.New("this file is larger than 32 MB")
	}
	return b, err
}

// Save writes an edited file and returns its new version. Without a version, it
// makes a new file. The file stays the same one, with its owner and rights. The
// text is complete in the guest before the file is touched.
func (p *Projects) Save(ctx context.Context, workspace, name, file, text, version string) (string, error) {
	full, err := inGuest(name, file)
	if err != nil {
		return "", err
	}
	if len(text) > files.MaxText {
		return "", errors.New("this is larger than 1 MB")
	}
	next := files.Version([]byte(text))
	const script = `new=$(mktemp) && trap 'rm -f "$new"' EXIT && cat > "$new" || exit
		sum() { sha256sum < "$1" | cut -d' ' -f1; }
		[ "$(sum "$new")" = "$3" ] || { echo "the text did not arrive complete" >&2; exit 1; }
		if [ -z "$2" ]; then
			[ ! -e "$1" ] && [ ! -L "$1" ] || { echo "there is a file with this name already" >&2; exit 1; }
		else
			[ -f "$1" ] || { echo "it does not exist any more" >&2; exit 1; }
			[ "$(sum "$1")" = "$2" ] || { echo "$4" >&2; exit 1; }
		fi
		cat "$new" > "$1"`
	_, err = p.feed(ctx, workspace, strings.NewReader(text), guest.CommandTimeout,
		"bash", "-c", script, "bash", full, version, next, files.ErrChanged.Error())
	if err != nil {
		return "", err
	}
	return next, nil
}

// NewFolder makes a folder.
func (p *Projects) NewFolder(ctx context.Context, workspace, name, dir string) error {
	full, err := inGuest(name, dir)
	if err != nil {
		return err
	}
	_, err = p.bash(ctx, workspace, `[ ! -e "$1" ] && [ ! -L "$1" ] || { echo "there is something with this name already" >&2; exit 1; }
		mkdir -- "$1"`, full)
	return err
}

// Rename gives a file or a folder another name in the same folder.
func (p *Projects) Rename(ctx context.Context, workspace, name, file, to string) error {
	if err := files.CheckName(to); err != nil {
		return err
	}
	full, err := ownPath(name, file)
	if err != nil {
		return err
	}
	// In a shared folder, another spelling can be the same file.
	same := ""
	if strings.EqualFold(path.Base(full), to) {
		same = "yes"
	}
	_, err = p.bash(ctx, workspace, `[ -e "$1" ] || [ -L "$1" ] || { echo "it does not exist any more" >&2; exit 1; }
		if [ ! -L "$1" ] && mountpoint -q -- "$1"; then echo "this is a shared folder: it has the name that it has on the Mac" >&2; exit 1; fi
		if [ -e "$2" ] || [ -L "$2" ]; then
			[ "$3" ] && [ "$1" -ef "$2" ] || { echo "there is something with this name already" >&2; exit 1; }
		fi
		mv -T -- "$1" "$2"`, full, path.Join(path.Dir(full), to), same)
	return err
}

// Delete removes a file, or a folder with all that is in it. There is no trash
// in a workspace. What is mounted in the folder, such as a share, stays.
func (p *Projects) Delete(ctx context.Context, workspace, name, file string) error {
	full, err := ownPath(name, file)
	if err != nil {
		return err
	}
	_, err = p.bash(ctx, workspace, `[ -e "$1" ] || [ -L "$1" ] || { echo "it does not exist any more" >&2; exit 1; }
		if [ ! -L "$1" ] && mountpoint -q -- "$1"; then echo "this is a shared folder: end the share instead" >&2; exit 1; fi
		rm -rf --one-file-system -- "$1"`, full)
	return err
}

// ownPath is the full path of something inside a project or the home folder,
// never one of these folders themselves or anything outside them.
func ownPath(name, file string) (string, error) {
	root, err := inGuest(name, "")
	if err != nil {
		return "", err
	}
	full, err := inGuest(name, file)
	if err == nil && !strings.HasPrefix(full, root+"/") {
		err = errors.New("this cannot be changed here")
	}
	return full, err
}

// Servers lists the TCP ports that programs in the workspace listen on and that
// its browser tabs can open.
func (p *Projects) Servers(ctx context.Context, workspace string) ([]int, error) {
	out, err := p.bash(ctx, workspace, `cat /proc/net/tcp /proc/net/tcp6 2>/dev/null; true`)
	if err != nil {
		return nil, err
	}
	return listening(string(out)), nil
}

// Ports that have no page: names, databases, Docker and Kubernetes itself.
var noPages = []int{22, 53, 2375, 2376, 2379, 2380, 3306, 5432, 6379, 6443, 6444, 9153, 27017}

// listening reads /proc/net/tcp: number, own address, other address, state. It
// leaves out what only containers reach, and the ports from 10000 on, where
// Kubernetes and its add-ons have dozens.
func listening(table string) []int {
	const listen = "0A"
	ports := []int{}
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != listen {
			continue
		}
		address, port, _ := strings.Cut(f[1], ":")
		switch strings.TrimLeft(address, "0") {
		case "", "100007F", "1000000", "FFFF00000100007F": // all addresses, 127.0.0.1, ::1
		default:
			continue
		}
		if n, err := strconv.ParseUint(port, 16, 16); err == nil && n > 0 && n < 10000 && !slices.Contains(noPages, int(n)) {
			ports = append(ports, int(n))
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

// Changes is the git state of a project.
type Changes struct {
	Repository bool     `json:"repository"`
	Branch     string   `json:"branch"`
	Upstream   string   `json:"upstream"` // empty if the branch is only here
	Ahead      int      `json:"ahead"`
	Behind     int      `json:"behind"`
	Files      []Change `json:"files"`
}

// Change is a file that differs from the last commit.
type Change struct {
	Path   string `json:"path"`
	Status string `json:"status"` // M, A, D, R, U for untracked or C for conflict
}

func (p *Projects) git(ctx context.Context, workspace, name string, args ...string) ([]byte, error) {
	dir, err := guest.ProjectDir(name)
	if err != nil {
		return nil, err
	}
	return p.run(ctx, workspace, guest.CommandTimeout, append([]string{"git", "-c", "safe.directory=*", "-c", "core.quotePath=false",
		"--no-optional-locks", "-C", dir}, args...)...)
}

// Changes lists what differs from the last commit.
func (p *Projects) Changes(ctx context.Context, workspace, name string) (Changes, error) {
	out, err := p.git(ctx, workspace, name, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		if strings.Contains(err.Error(), "not a git repository") {
			return Changes{Files: []Change{}}, nil
		}
		return Changes{}, err
	}
	return parseStatus(string(out)), nil
}

func parseStatus(out string) Changes {
	c := Changes{Repository: true, Files: []Change{}}
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		r := records[i]
		field := func(n int) string { // the n-th field and all after it
			f := strings.SplitN(r, " ", n+1)
			if len(f) <= n {
				return ""
			}
			return f[n]
		}
		add := func(file, status string) {
			if file != "" {
				c.Files = append(c.Files, Change{file, status})
			}
		}
		switch {
		case strings.HasPrefix(r, "# branch.head "):
			c.Branch = field(2)
		case strings.HasPrefix(r, "# branch.upstream "):
			c.Upstream = field(2)
		case strings.HasPrefix(r, "# branch.ab "):
			fmt.Sscanf(field(2), "+%d -%d", &c.Ahead, &c.Behind)
		case strings.HasPrefix(r, "1 "):
			add(field(8), letter(field(1)))
		case strings.HasPrefix(r, "2 "):
			add(field(9), "R")
			i++ // the old name follows
		case strings.HasPrefix(r, "u "):
			add(field(10), "C")
		case strings.HasPrefix(r, "? "):
			add(field(1), "U")
		}
	}
	return c
}

// letter sums up git's two status letters, for the index and for the files.
func letter(xy string) string {
	switch {
	case strings.HasPrefix(xy, "A"):
		return "A"
	case len(xy) >= 2 && strings.Contains(xy[:2], "D"):
		return "D"
	}
	return "M"
}

// Diff returns how a file differs from the last commit.
func (p *Projects) Diff(ctx context.Context, workspace, name, file, status string) (string, error) {
	args := []string{"diff", "--no-color", "--no-ext-diff", "HEAD", "--", file}
	if status == "U" {
		args = []string{"diff", "--no-color", "--no-ext-diff", "--no-index", "--", "/dev/null", file}
	}
	out, err := p.git(ctx, workspace, name, args...)
	if err != nil && len(out) == 0 { // --no-index exits with 1 for a difference
		return "", err
	}
	if len(out) > maxText {
		return "", errors.New("this difference is larger than 1 MB")
	}
	return strings.ToValidUTF8(string(out), "\uFFFD"), nil
}

// Review is the pull or merge request of a project's branch.
type Review struct {
	Kind   string  `json:"kind"` // PR or MR, empty if there is none
	Note   string  `json:"note"` // why there is none
	Number int     `json:"number"`
	Title  string  `json:"title"`
	State  string  `json:"state"` // open, draft, merged or closed
	URL    string  `json:"url"`
	Review string  `json:"review"`
	Checks []Check `json:"checks"`
}

// Check is one CI job.
type Check struct {
	Name  string `json:"name"`
	State string `json:"state"` // passed, failed or running
}

// Review looks up the request of the current branch with gh or glab, which
// the user has signed in to on the Mac. They get only checked names from the
// project.
func (p *Projects) Review(ctx context.Context, workspace, name string) (Review, error) {
	remote, err := p.git(ctx, workspace, name, "remote", "get-url", "origin")
	if err != nil {
		return Review{Note: "This project has no remote named origin."}, nil
	}
	branch, err := p.git(ctx, workspace, name, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return Review{Note: "No branch is checked out."}, nil
	}
	host, repo := parseRemote(strings.TrimSpace(string(remote)))
	b := strings.TrimSpace(string(branch))
	if repo == "" || strings.HasPrefix(b, "-") {
		return Review{Note: "The remote is not a hosted repository."}, nil
	}
	var tool string
	var args []string
	switch {
	case host == "github.com":
		tool, args = "gh", []string{"pr", "view", b, "-R", repo, "--json", "number,title,state,isDraft,url,reviewDecision,statusCheckRollup"}
	case host == "gitlab.com" || strings.HasPrefix(host, "gitlab."):
		tool, args = "glab", []string{"mr", "view", b, "-R", "https://" + host + "/" + repo, "-F", "json"}
	default:
		return Review{Note: "Requests are shown for GitHub and GitLab. This project is on " + host + "."}, nil
	}
	exe := findTool(tool)
	if exe == "" {
		return Review{Note: fmt.Sprintf("Install %s and sign in to see requests: brew install %s", tool, tool)}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, guest.CommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = "/"
	stderr := &guest.Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		message := strings.ToLower(stderr.String())
		if strings.Contains(message, "no pull requests found") || strings.Contains(message, "no open merge request") {
			return Review{Note: "No request for branch " + b + "."}, nil
		}
		return Review{}, errors.New(guest.Explain(stderr.String()))
	}
	if tool == "gh" {
		return parsePR(out)
	}
	return parseMR(out)
}

// findTool looks where Homebrew installs, because an app that was opened from
// the Finder does not get the PATH of the user's shell.
func findTool(name string) string {
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
		if exe := filepath.Join(dir, name); exec.Command(exe, "--version").Run() == nil {
			return exe
		}
	}
	return ""
}

var repoPath = regexp.MustCompile(`^[A-Za-z0-9_][\w.-]*(/[A-Za-z0-9_.][\w.-]*)+$`)

var hostName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

// parseRemote splits a git remote into host and repository.
func parseRemote(remote string) (host, repo string) {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, repo = u.Hostname(), strings.Trim(u.Path, "/")
	} else if h, r, ok := strings.Cut(remote, ":"); ok { // git@host:owner/repo
		host, repo = h[strings.LastIndex(h, "@")+1:], r
	}
	host, repo = strings.ToLower(host), strings.TrimSuffix(repo, ".git")
	if !hostName.MatchString(host) || !repoPath.MatchString(repo) {
		return host, ""
	}
	return host, repo
}

func parsePR(b []byte) (Review, error) {
	var pr struct {
		Number                            int
		Title, State, URL, ReviewDecision string
		IsDraft                           bool
		StatusCheckRollup                 []struct{ Name, Context, Status, Conclusion, State string }
	}
	if err := json.Unmarshal(b, &pr); err != nil {
		return Review{}, errors.New("gh returned no usable answer")
	}
	r := Review{Kind: "PR", Number: pr.Number, Title: pr.Title, State: strings.ToLower(pr.State), URL: pr.URL, Checks: []Check{},
		Review: map[string]string{"APPROVED": "Approved", "CHANGES_REQUESTED": "Changes requested", "REVIEW_REQUIRED": "Review required"}[pr.ReviewDecision]}
	if pr.IsDraft && r.State == "open" {
		r.State = "draft"
	}
	for _, c := range pr.StatusCheckRollup {
		state := "running"
		switch cmp.Or(c.Conclusion, c.State) {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			state = "passed"
		case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
			state = "failed"
		}
		r.Checks = append(r.Checks, Check{cmp.Or(c.Name, c.Context), state})
	}
	return r, nil
}

func parseMR(b []byte) (Review, error) {
	var mr struct {
		IID          int    `json:"iid"`
		Title        string `json:"title"`
		State        string `json:"state"`
		URL          string `json:"web_url"`
		Draft        bool   `json:"draft"`
		HeadPipeline *struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"head_pipeline"`
	}
	if err := json.Unmarshal(b, &mr); err != nil {
		return Review{}, errors.New("glab returned no usable answer")
	}
	r := Review{Kind: "MR", Number: mr.IID, Title: mr.Title, State: mr.State, URL: mr.URL, Checks: []Check{}}
	if r.State == "opened" {
		r.State = "open"
		if mr.Draft {
			r.State = "draft"
		}
	}
	if p := mr.HeadPipeline; p != nil {
		state := "running"
		switch p.Status {
		case "success", "skipped", "manual":
			state = "passed"
		case "failed", "canceled":
			state = "failed"
		}
		r.Checks = append(r.Checks, Check{"Pipeline " + strconv.Itoa(p.ID), state})
	}
	return r, nil
}
