package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"
	"z.gfire.dev/gvx/pkg/rungvx"

	"go-workspace/internal/control"
)

const appUsage = `These commands control the running go-workspace app.

  go-workspace workspace list [--json]
  go-workspace workspace create NAME [--project PROJECT [--branch BRANCH] [--from BASE]]
  go-workspace workspace start | stop NAME
  go-workspace workspace pause | resume NAME        programs stop where they are, and keep their memory
  go-workspace workspace remove NAME [--yes]        deletes everything in it
  go-workspace workspace exec NAME [-p FOLDER] [--] COMMAND [ARG...]
  go-workspace workspace shell NAME [-p FOLDER]
  go-workspace workspace access NAME [--json]       whether this computer may use its docker and k3s,
                                                    and whether tailscale may run in it
  go-workspace workspace access NAME docker | k3s | tailscale on | off
  go-workspace workspace shares NAME [--json]       the folders of this Mac that it can use
  go-workspace workspace share NAME FOLDER [--read-only]
  go-workspace workspace unshare NAME FOLDER

  go-workspace project list [--in WORKSPACE] [--json]
  go-workspace project add ADDRESS
  go-workspace project open PROJECT --in WORKSPACE [--branch BRANCH] [--from BASE]
  go-workspace project sync PROJECT                 with GitHub or GitLab, both ways
  go-workspace project remove PROJECT [--yes]       forgets it and its tasks
  go-workspace project remove FOLDER --in WORKSPACE [--yes]
                                                    deletes its files in there

  go-workspace disk [usage] [NAME] [--all] [--json] what the workspaces take, and what is free
  go-workspace disk clean [NAME] [--yes]            deletes Docker's build cache and old Linux systems;
                                                    images, volumes and snapshots stay

  go-workspace link create [ADDRESS[:PORT]] [--terminal]
                                                    prints a link: paste it in the app of another
                                                    Mac, under Remote servers. ADDRESS is how that
                                                    Mac reaches this computer
  go-workspace link list [--json]
  go-workspace link terminal ID [--off]             may the link open terminals outside the workspaces?
                                                    They can do whatever you can
  go-workspace link remove ID                       ends it, and what uses it

  go-workspace proxy NAME HOST PORT                 one connection from the workspace. For ssh:
                                                    ssh -o ProxyCommand='go-workspace proxy NAME %h %p' HOST
  go-workspace proxy NAME [--off]                   opens a SOCKS and HTTP proxy on 127.0.0.1 that
                                                    uses the network of the workspace, and prints
                                                    where. NAME may be on another computer, such as
                                                    work:main

"sandbox" and "ws" are short for "workspace". A workspace is named by its name
or ID.
`

// app runs the commands of the app.
type app struct {
	call func(method string, in control.Request, out any) error
	exec func(args []string) int // of rungvx
	// connect relays this program's input and output to an address, which is
	// looked up in the workspace.
	connect func(workspace, address string) error
	in      *bufio.Reader
	out     io.Writer
	err     io.Writer
	isTerm  bool // both ends of the command are a terminal
	asks    bool // someone can answer a question
}

func appCommand(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	stdin := term.IsTerminal(int(os.Stdin.Fd()))
	a := &app{
		call: func(method string, in control.Request, out any) error {
			socket, err := control.Socket()
			if err != nil {
				return err
			}
			return control.Call(ctx, socket, method, in, out)
		},
		exec: func(args []string) int {
			stop() // Control-C is for the command
			return rungvx.MainWithPlugins(args, &plugin{})
		},
		connect: func(workspace, address string) error {
			socket, err := control.Socket()
			if err != nil {
				return err
			}
			c, err := control.Connect(ctx, socket, workspace, address)
			if err != nil {
				return err
			}
			defer c.Close()
			control.Relay(standard{}, c)
			return nil
		},
		in: bufio.NewReader(os.Stdin), out: os.Stdout, err: os.Stderr,
		isTerm: stdin && term.IsTerminal(int(os.Stdout.Fd())),
		asks:   stdin && term.IsTerminal(int(os.Stderr.Fd())),
	}
	return a.run(args)
}

// standard is the input and output of this program.
type standard struct{}

func (standard) Read(b []byte) (int, error)  { return os.Stdin.Read(b) }
func (standard) Write(b []byte) (int, error) { return os.Stdout.Write(b) }

// errUsage asks for the overview.
type errUsage string

func (e errUsage) Error() string { return string(e) }

func (a *app) run(args []string) int {
	code, err := a.command(args)
	var usage errUsage
	switch {
	case errors.Is(err, flag.ErrHelp):
		io.WriteString(a.out, appUsage)
		return 0
	case errors.As(err, &usage):
		fmt.Fprintf(a.err, "go-workspace: %s\n\n%s", usage, appUsage)
		return 2
	case errors.Is(err, context.Canceled):
		return 130
	case err != nil:
		fmt.Fprintln(a.err, "go-workspace:", err)
		return 1
	}
	return code
}

func (a *app) command(args []string) (int, error) {
	kind, do := args[0], ""
	if len(args) > 1 {
		do, args = args[1], args[2:]
	}
	if kind == "disk" && do != "clean" && do != "usage" && do != "help" && do != "-h" && do != "--help" { // disk [NAME]
		if do == "" {
			args = nil
		} else {
			args = append([]string{do}, args...)
		}
		do = "usage"
	}
	if do == "" || do == "help" || do == "-h" || do == "--help" {
		return 0, flag.ErrHelp
	}
	if kind == "proxy" {
		return 0, a.proxy(do, args)
	}
	fs := flag.NewFlagSet(do, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var r control.Request
	var asJSON, yes, all, off bool
	flags := map[string][]string{
		"workspace list": {"json"}, "workspace create": {"project", "branch", "from"}, "workspace start": nil, "workspace stop": nil, "workspace pause": nil, "workspace resume": nil,
		"workspace remove": {"yes"}, "workspace exec": {"p"}, "workspace shell": {"p"},
		"workspace access": {"json"}, "workspace shares": {"json"}, "workspace share": {"read-only"}, "workspace unshare": nil,
		"link create": {"terminal"}, "link list": {"json"}, "link terminal": {"off"}, "link remove": nil,
		"disk usage": {"all", "json"}, "disk clean": {"yes"},
		"project list": {"in", "json"}, "project add": nil, "project open": {"in", "branch", "from"}, "project sync": nil, "project remove": {"in", "yes"},
	}
	name := kind + " " + do
	if kind != "project" && kind != "disk" && kind != "link" {
		name = "workspace " + do
	}
	takes, known := flags[name]
	if !known {
		return 0, errUsage("there is no command " + name)
	}
	for _, f := range takes {
		switch f {
		case "json":
			fs.BoolVar(&asJSON, f, false, "")
		case "read-only":
			fs.BoolVar(&r.ReadOnly, f, false, "")
		case "yes":
			fs.BoolVar(&yes, f, false, "")
			fs.BoolVar(&yes, "y", false, "")
		case "terminal":
			fs.BoolVar(&r.Terminal, f, false, "")
		case "off":
			fs.BoolVar(&off, f, false, "")
		case "all":
			fs.BoolVar(&all, f, false, "")
		case "in":
			fs.StringVar(&r.Workspace, f, "", "")
		case "project", "p":
			fs.StringVar(&r.Project, f, "", "")
		case "branch":
			fs.StringVar(&r.Branch, f, "", "")
		case "from":
			fs.StringVar(&r.Base, f, "", "")
		}
	}
	// Flags may come before and after the name. What follows is for exec only.
	parse := func(args []string) error {
		err := fs.Parse(args)
		if err != nil && !errors.Is(err, flag.ErrHelp) {
			err = errUsage(name + ": " + err.Error())
		}
		return err
	}
	if err := parse(args); err != nil {
		return 0, err
	}
	var subject string
	if do != "list" {
		if subject = fs.Arg(0); subject == "" && kind != "disk" && name != "link create" {
			return 0, errUsage(name + ": the name is missing")
		}
		if err := parse(fs.Args()[min(1, fs.NArg()):]); err != nil {
			return 0, err
		}
	}
	rest := fs.Args()
	if do == "share" || do == "unshare" {
		if len(rest) == 0 {
			return 0, errUsage(name + ": the folder is missing")
		}
		folder, err := filepath.Abs(rest[0])
		if err != nil {
			return 0, err
		}
		if err := parse(rest[1:]); err != nil {
			return 0, err
		}
		r.Folder, rest = folder, fs.Args()
	}
	if name == "workspace access" && len(rest) > 0 {
		if len(rest) != 2 || rest[1] != "on" && rest[1] != "off" {
			return 0, errUsage(name + ": give a service, and on or off")
		}
		return 0, a.call("access", control.Request{Workspace: subject, Name: rest[0], Off: rest[1] == "off"}, nil)
	}
	if do != "exec" && len(rest) > 0 {
		return 0, errUsage(name + ": unexpected " + rest[0])
	}

	switch name {
	case "workspace list":
		var list []control.Workspace
		if err := a.call("workspaces", r, &list); err != nil {
			return 0, err
		}
		return 0, a.table(asJSON, list, "ID\tNAME\tSTATE", func(row func(...any)) {
			for _, w := range list {
				state := w.State
				if w.Problem != "" {
					state += ": " + w.Problem
				}
				row(w.ID, w.Name, state)
			}
		})
	case "workspace create":
		if r.Project == "" && (r.Branch != "" || r.Base != "") {
			return 0, errUsage(name + ": --branch and --from need --project")
		}
		var w control.Workspace
		if err := a.call("create", control.Request{Name: subject}, &w); err != nil {
			return 0, err
		}
		if r.Project == "" {
			fmt.Fprintln(a.out, w.ID)
			return 0, nil
		}
		fmt.Fprintf(a.err, "Starting %s\n", w.Name)
		err := a.call("start", control.Request{Workspace: w.ID}, nil)
		if err == nil {
			r.Workspace = w.ID
			err = a.open(r)
		}
		if err != nil {
			return 0, fmt.Errorf("the workspace %s was created, but: %w", w.ID, err)
		}
		return 0, nil
	case "workspace start", "workspace stop", "workspace pause", "workspace resume":
		var w control.Workspace
		if err := a.call(do, control.Request{Workspace: subject}, &w); err != nil {
			return 0, err
		}
		fmt.Fprintf(a.out, "%s is %s\n", w.Name, w.State)
		if w.Problem != "" {
			fmt.Fprintln(a.err, w.Problem)
		}
		return 0, nil
	case "workspace shares":
		var list []control.Share
		if err := a.call("shares", control.Request{Workspace: subject}, &list); err != nil {
			return 0, err
		}
		return 0, a.table(asJSON, list, "FOLDER\tACCESS", func(row func(...any)) {
			for _, s := range list {
				access := "read and write"
				if s.ReadOnly {
					access = "read only"
				}
				if s.Problem != "" {
					access = "not there: " + s.Problem
				}
				row(s.Path, access)
			}
		})
	case "workspace access":
		var list []control.Access
		if err := a.call("access", control.Request{Workspace: subject}, &list); err != nil {
			return 0, err
		}
		return 0, a.table(asJSON, list, "SERVICE\tACCESS", func(row func(...any)) {
			for _, s := range list {
				row(s.Service, map[bool]string{true: "on", false: "off"}[s.On])
			}
		})
	case "workspace share", "workspace unshare":
		r.Workspace = subject
		return 0, a.call(do, r, nil)
	case "workspace remove":
		if err := a.confirm(yes, "This deletes the workspace "+subject+" with everything in it."); err != nil {
			return 0, err
		}
		return 0, a.call("remove", control.Request{Workspace: subject}, nil)
	case "workspace exec", "workspace shell":
		// The login shell sets the same PATH as in the app's terminals.
		argv := append([]string{"/bin/sh", "-lc", `exec "$@"`, "sh"}, rest...)
		if do == "shell" {
			argv = []string{"/bin/sh", "-c", "exec $(command -v bash || echo /bin/sh) -l"}
		} else if len(rest) == 0 {
			return 0, errUsage(name + ": the command is missing")
		}
		r.Workspace = subject
		var p control.Place
		if err := a.call("place", r, &p); err != nil {
			return 0, err
		}
		args := []string{"exec", "-S", p.Socket, "-i", "-w", p.Dir, "-e", "HOME=/root"}
		if a.isTerm {
			terminal := os.Getenv("TERM")
			if terminal == "" || strings.HasSuffix(terminal, "ghostty") || strings.HasSuffix(terminal, "kitty") { // unknown in the guest
				terminal = "xterm-256color"
			}
			args = append(args, "-t", "-e", "TERM="+terminal)
		}
		return a.exec(append(append(args, "--"), argv...)), nil
	case "link create":
		var k control.Link
		if err := a.call("link-create", control.Request{Name: subject, Terminal: r.Terminal}, &k); err != nil {
			return 0, err
		}
		fmt.Fprintf(a.err, "Link %s leads to %s. Who has it can use the workspaces here, so treat it like a password.\nIt is shown only this once. In the app of the other Mac: Remote servers, then paste it.\n\n", k.ID, k.Address)
		fmt.Fprintln(a.out, k.Text)
		return 0, nil
	case "link list":
		var list []control.Link
		if err := a.call("links", r, &list); err != nil {
			return 0, err
		}
		return 0, a.table(asJSON, list, "ID\tADDRESS\tTERMINAL\tLAST USED", func(row func(...any)) {
			for _, k := range list {
				terminal, used := "no", "never"
				if k.Terminal {
					terminal = "yes"
				}
				if k.Active {
					used = "now"
				} else if !k.Used.IsZero() {
					used = k.Used.Local().Format("2006-01-02 15:04")
				}
				row(k.ID, k.Address, terminal, used)
			}
		})
	case "link terminal":
		return 0, a.call("link-terminal", control.Request{Name: subject, Terminal: !off}, nil)
	case "link remove":
		return 0, a.call("link-remove", control.Request{Name: subject}, nil)
	case "disk usage":
		return 0, a.disk(subject, asJSON, all)
	case "disk clean":
		return 0, a.clean(subject, yes)
	case "project list":
		if r.Workspace != "" {
			var list []control.Checkout
			if err := a.call("checkouts", r, &list); err != nil {
				return 0, err
			}
			return 0, a.table(asJSON, list, "FOLDER\tBRANCH\tWORKTREE OF", func(row func(...any)) {
				for _, c := range list {
					row(c.Name, c.Branch, c.Repo)
				}
			})
		}
		var list []control.Project
		if err := a.call("projects", r, &list); err != nil {
			return 0, err
		}
		return 0, a.table(asJSON, list, "PROJECT\tADDRESS\tOPEN TASKS", func(row func(...any)) {
			for _, p := range list {
				row(p.ID, p.Address, p.Open)
			}
		})
	case "project add":
		var p control.Project
		if err := a.call("add", control.Request{Project: subject}, &p); err != nil {
			return 0, err
		}
		fmt.Fprintln(a.out, p.ID)
		return 0, nil
	case "project open":
		if r.Workspace == "" {
			return 0, errUsage(name + ": --in WORKSPACE is missing")
		}
		r.Project = subject
		return 0, a.open(r)
	case "project sync":
		var p control.Project
		if err := a.call("sync", control.Request{Project: subject}, &p); err != nil {
			return 0, err
		}
		fmt.Fprintf(a.out, "%s: %d open tasks of %d\n", p.ID, p.Open, p.Tasks)
		return 0, nil
	default: // project remove
		method, warning := "forget", "This forgets the project "+subject+" and its tasks. Issues, and clones in workspaces, stay."
		if r.Workspace != "" {
			method, warning = "close", "This deletes the folder "+subject+" in "+r.Workspace+", with all changes that were not pushed."
		}
		if err := a.confirm(yes, warning); err != nil {
			return 0, err
		}
		r.Project = subject
		return 0, a.call(method, r, nil)
	}
}

// proxy is how other programs use the network of a workspace.
func (a *app) proxy(workspace string, args []string) error {
	switch {
	case strings.HasPrefix(workspace, "-"):
		return errUsage("proxy: the name is missing")
	case len(args) == 0 || len(args) == 1 && args[0] == "--off":
		var p control.Proxy
		if err := a.call("proxy", control.Request{Workspace: workspace, Off: len(args) == 1}, &p); err != nil {
			return err
		}
		if p.Problem != "" {
			return errors.New(p.Problem)
		}
		if p.Address != "" {
			fmt.Fprintln(a.out, p.Address)
		}
		return nil
	case len(args) == 2:
		return a.connect(workspace, net.JoinHostPort(strings.Trim(args[0], "[]"), args[1]))
	}
	return errUsage("proxy: give a host and a port, or neither")
}

// disk prints the blocks as an outline. Small ones need all.
func (a *app) disk(workspace string, asJSON, all bool) error {
	var d control.Disk
	if err := a.call("disk", control.Request{Workspace: workspace}, &d); err != nil {
		return err
	}
	if !asJSON {
		defer fmt.Fprintf(a.out, "\n%s free of %s on this Mac\n", size(d.Free), size(d.Total))
	}
	return a.table(asJSON, d, "SIZE\tWHAT", func(row func(...any)) {
		var show func(b control.Block, depth int)
		show = func(b control.Block, depth int) {
			note := ""
			if canClean(b) {
				note = "  (disk clean deletes it)"
			}
			row(size(b.Size), strings.Repeat("  ", depth)+b.Name+note)
			small, count := int64(0), 0
			for _, p := range b.Parts {
				if all || p.Size >= 50e6 || canClean(p) {
					show(p, depth+1)
				} else {
					small, count = small+p.Size, count+1
				}
			}
			if count > 0 {
				row(size(small), fmt.Sprintf("%s%d smaller", strings.Repeat("  ", depth+1), count))
			}
		}
		show(d.All, 0)
	})
}

// canClean says whether a block is of no use but speed.
func canClean(b control.Block) bool { return b.Clean == "build-cache" || b.Clean == "old-systems" }

func (a *app) clean(workspace string, yes bool) error {
	r := control.Request{Workspace: workspace}
	var before, after control.Disk
	if err := a.call("disk", r, &before); err != nil {
		return err
	}
	var found []control.Block
	var find func(b control.Block, in string)
	find = func(b control.Block, in string) {
		if canClean(b) && b.Size > 0 {
			fmt.Fprintf(a.err, "%8s  %s, %s\n", size(b.Size), in, b.Name)
			found = append(found, b)
		}
		for _, p := range b.Parts {
			top := in
			if b.Name == "go-workspace" {
				top = p.Name
			}
			find(p, top)
		}
	}
	find(before.All, before.All.Name)
	if len(found) == 0 {
		fmt.Fprintln(a.out, "There is nothing to clean. Docker must be running for its build cache to show.")
		return nil
	}
	if err := a.confirm(yes, "This deletes the above. The next docker build takes longer."); err != nil {
		return err
	}
	for _, b := range found {
		if err := a.call("clean", control.Request{Workspace: b.Workspace, Name: b.Clean}, nil); err != nil {
			return err
		}
	}
	if err := a.call("disk", r, &after); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Freed %s. %s free of %s on this Mac\n", size(max(0, before.All.Size-after.All.Size)), size(after.Free), size(after.Total))
	return nil
}

func size(n int64) string {
	f, unit := float64(n), 0
	for ; f >= 999.5 && unit < 4; unit++ {
		f /= 1000
	}
	digits := 0
	if unit > 0 && f < 9.95 {
		digits = 1
	}
	return fmt.Sprintf("%.*f %s", digits, f, []string{"B", "KB", "MB", "GB", "TB"}[unit])
}

func (a *app) open(r control.Request) error {
	var c control.Checkout
	if err := a.call("open", r, &c); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%s is in /projects/%s of %s\n", c.Branch, c.Name, r.Workspace)
	return nil
}

func (a *app) table(asJSON bool, list any, head string, fill func(row func(...any))) error {
	if asJSON {
		e := json.NewEncoder(a.out)
		e.SetIndent("", "  ")
		return e.Encode(list)
	}
	w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, head)
	fill(func(cells ...any) {
		for i, c := range cells {
			if i > 0 {
				fmt.Fprint(w, "\t")
			}
			// Names come from repositories; they must not control the terminal.
			fmt.Fprint(w, strings.Map(func(r rune) rune {
				if r < ' ' || r >= 0x7f && r < 0xa0 {
					return '?'
				}
				return r
			}, fmt.Sprint(c)))
		}
		fmt.Fprintln(w)
	})
	return w.Flush()
}

func (a *app) confirm(yes bool, warning string) error {
	if yes {
		return nil
	}
	if !a.asks {
		return errors.New(warning + " Add --yes to do it.")
	}
	fmt.Fprint(a.err, warning, " Continue? [y/N] ")
	answer, _ := a.in.ReadString('\n')
	if s := strings.ToLower(strings.TrimSpace(answer)); s != "y" && s != "yes" {
		return errors.New("nothing was changed")
	}
	return nil
}
