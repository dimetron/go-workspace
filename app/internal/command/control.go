// Package command answers the go-workspace command line tool.
package command

import (
	"context"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/proxy"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/control"
)

// Listen lets the command line tool control the app. The app also works
// without it, so a failure is only logged.
//
// The names that proxies get may be of workspaces on other computers, such as
// work:main.
func Listen(w *workspace.Workspaces, b *project.Board, links *remote.Links, proxies *proxy.Proxies) {
	socket, err := control.Socket()
	if err == nil {
		all := methods(w, b)
		maps.Copy(all, linkMethods(links))
		all["proxy"] = func(_ context.Context, r control.Request) (any, error) {
			id, err := anywhere(w, r.Workspace)
			if err != nil {
				return nil, err
			}
			s, err := proxies.SetProxy(id, !r.Off)
			return control.Proxy{Address: s.Address, Problem: s.Error}, err
		}
		l, lerr := control.Listen(socket)
		if err = lerr; err == nil {
			mux := control.Handler(all)
			control.HandleConnect(mux, func(workspace, address string) (net.Conn, error) {
				id, err := anywhere(w, workspace)
				if err != nil {
					return nil, err
				}
				return proxies.Connect(id, address)
			})
			err = http.Serve(l, mux)
		}
	}
	log.Print("command line: ", err)
}

// anywhere is the ID of a workspace here, or of one on another computer.
func anywhere(w *workspace.Workspaces, name string) (string, error) {
	if _, _, ok := remote.RemoteID(name); ok {
		return name, nil
	}
	s, err := w.Named(name)
	return s.ID, err
}

// linkMethods let a server without a window give access to itself.
func linkMethods(l *remote.Links) map[string]control.Method {
	list := func() []control.Link {
		out := []control.Link{}
		for _, k := range l.Sharing().Links {
			out = append(out, control.Link{ID: k.ID, Address: k.Address, Active: k.Active, Terminal: k.Shell, Used: k.Used})
		}
		return out
	}
	return map[string]control.Method{
		"links": func(context.Context, control.Request) (any, error) { return list(), nil },
		"link-create": func(_ context.Context, r control.Request) (any, error) {
			if r.Name == "" {
				addresses := l.Sharing().Addresses
				if len(addresses) == 0 {
					return nil, errors.New("this computer has no address in a network: name the one that others use for it")
				}
				r.Name = addresses[0].Address
			}
			text, err := l.Create(r.Name)
			if err != nil {
				return nil, err
			}
			k := list()[0] // the newest
			if r.Terminal {
				if err := l.AllowShell(k.ID, true); err != nil {
					return nil, err
				}
			}
			k.Terminal, k.Text = r.Terminal, text
			return k, nil
		},
		"link-remove":   func(_ context.Context, r control.Request) (any, error) { return nil, l.Revoke(r.Name) },
		"link-terminal": func(_ context.Context, r control.Request) (any, error) { return nil, l.AllowShell(r.Name, r.Terminal) },
	}
}

func methods(w *workspace.Workspaces, b *project.Board) map[string]control.Method {
	describe := func(s workspace.Workspace) (control.Workspace, error) {
		st, err := w.Status(s.ID)
		return control.Workspace{ID: s.ID, Name: s.Name, State: st.State, Problem: st.Error}, err
	}
	describeProject := func(r project.Repository) control.Project {
		p := control.Project{ID: r.ID, Address: r.Address, Forge: r.Forge, Tasks: len(r.Tasks), Synced: r.Synced}
		for _, t := range r.Tasks {
			if t.State != "done" {
				p.Open++
			}
		}
		return p
	}
	// changed tells the window about projects that it did not change itself.
	changed := func(id string) { w.Emit("projects", workspace.State{Workspace: id}) }
	// in adapts a method that works on one workspace.
	in := func(do func(context.Context, workspace.Workspace, control.Request) (any, error)) control.Method {
		return func(ctx context.Context, r control.Request) (any, error) {
			s, err := w.Named(r.Workspace)
			if err != nil {
				return nil, err
			}
			return do(ctx, s, r)
		}
	}
	return map[string]control.Method{
		"workspaces": func(context.Context, control.Request) (any, error) {
			out := []control.Workspace{}
			for _, s := range w.List() {
				if c, err := describe(s); err == nil { // else it was just deleted
					out = append(out, c)
				}
			}
			return out, nil
		},
		"create": func(_ context.Context, r control.Request) (any, error) {
			s, err := w.Create(r.Name)
			if err != nil {
				return nil, err
			}
			return describe(s)
		},
		"start": in(func(_ context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			// Start would restart one that runs, and end what runs in it.
			if st, err := w.Status(s.ID); err != nil || st.State != "stopped" {
				if err == nil && st.State == "paused" {
					err = w.Resume(s.ID)
				} else if err == nil && st.State != "running" {
					err = errors.New(s.Name + " is " + st.State + " already")
				}
				if err != nil {
					return nil, err
				}
				return describe(s)
			}
			if err := w.Start(s.ID, s.Settings); err != nil {
				return nil, err
			}
			return describe(s)
		}),
		"stop": in(func(_ context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			if err := w.Stop(s.ID); err != nil {
				return nil, err
			}
			return describe(s)
		}),
		"pause": in(func(_ context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			if err := w.Pause(s.ID); err != nil {
				return nil, err
			}
			return describe(s)
		}),
		"resume": in(func(_ context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			if err := w.Resume(s.ID); err != nil {
				return nil, err
			}
			return describe(s)
		}),
		"remove": in(func(_ context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			return nil, w.Delete(s.ID)
		}),
		"access": in(func(ctx context.Context, s workspace.Workspace, r control.Request) (any, error) {
			if r.Name != "" {
				return nil, w.SetAccess(ctx, s.ID, r.Name, !r.Off)
			}
			g, err := w.Guest(s.ID)
			if err != nil {
				return nil, err
			}
			var out []control.Access
			for _, service := range guest.Services {
				out = append(out, control.Access{Service: service, On: g.Allows(service)})
			}
			return out, nil
		}),
		"shares": in(func(_ context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			return w.Shares(s.ID)
		}),
		"share": in(func(ctx context.Context, s workspace.Workspace, r control.Request) (any, error) {
			return nil, w.Share(ctx, s.ID, r.Folder, r.ReadOnly)
		}),
		"unshare": in(func(ctx context.Context, s workspace.Workspace, r control.Request) (any, error) {
			return nil, w.Unshare(ctx, s.ID, r.Folder)
		}),
		// place says where a command runs. The tool connects to the guest itself.
		"place": in(func(ctx context.Context, s workspace.Workspace, r control.Request) (any, error) {
			g, err := w.Guest(s.ID)
			if err != nil {
				return nil, err
			}
			p := g.Current()
			if p == nil {
				return nil, errors.New(s.Name + " is not running; start it with: go-workspace workspace start " + s.ID)
			}
			if g.Status().State == "paused" {
				return nil, errors.New(s.Name + " is paused; go on with: go-workspace workspace resume " + s.ID)
			}
			if r.Project != "" {
				list, err := b.Projects.List(ctx, s.ID)
				if err != nil {
					return nil, err
				}
				if !slices.ContainsFunc(list, func(p project.Project) bool { return p.Name == r.Project }) {
					return nil, errors.New("there is no project " + r.Project + " in " + s.Name)
				}
			}
			return control.Place{Socket: p.Socket(), Dir: guest.Workdir(r.Project)}, nil
		}),
		"checkouts": in(func(ctx context.Context, s workspace.Workspace, _ control.Request) (any, error) {
			list, err := b.Projects.List(ctx, s.ID)
			out := []control.Checkout{}
			for _, p := range list {
				out = append(out, control.Checkout{Name: p.Name, Branch: p.Branch, Repo: p.Repo})
			}
			return out, err
		}),
		"open": in(func(ctx context.Context, s workspace.Workspace, r control.Request) (any, error) {
			repo, err := b.Named(r.Project)
			if err != nil {
				return nil, err
			}
			if r.Branch == "" {
				refs, err := b.Branches(ctx, repo.ID)
				if err != nil {
					return nil, err
				}
				r.Branch = refs.Default
			}
			p, err := b.Projects.Open(ctx, s.ID, repo.Address, r.Branch, r.Base)
			if err != nil {
				return nil, err
			}
			changed(s.ID)
			return control.Checkout{Name: p.Name, Branch: p.Branch, Repo: p.Repo}, nil
		}),
		"close": in(func(ctx context.Context, s workspace.Workspace, r control.Request) (any, error) {
			list, err := b.Projects.List(ctx, s.ID)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(list, func(p project.Project) bool { return p.Name == r.Project }) {
				return nil, errors.New("there is no project " + r.Project + " in " + s.Name)
			}
			defer changed(s.ID)
			return nil, b.Projects.Remove(ctx, s.ID, r.Project)
		}),
		"disk": func(ctx context.Context, r control.Request) (any, error) {
			d, err := w.Disk(ctx)
			if err != nil || r.Workspace == "" {
				return d, err
			}
			s, err := w.Named(r.Workspace)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(d.All.Parts, func(b guest.Block) bool { return b.Workspace == s.ID })
			if i < 0 {
				return nil, errors.New("there is no workspace " + r.Workspace)
			}
			d.All = d.All.Parts[i]
			return d, nil
		},
		// clean frees what can be made again. Snapshots are not among that.
		"clean": func(ctx context.Context, r control.Request) (any, error) {
			switch r.Name {
			case "old-systems":
				return nil, w.CleanUp(ctx, "", r.Name)
			case "build-cache":
				s, err := w.Named(r.Workspace)
				if err != nil {
					return nil, err
				}
				return nil, w.CleanUp(ctx, s.ID, r.Name)
			}
			return nil, errors.New("cannot clean " + r.Name)
		},
		"projects": func(context.Context, control.Request) (any, error) {
			out := []control.Project{}
			for _, r := range b.Repositories() {
				out = append(out, describeProject(r))
			}
			return out, nil
		},
		"add": func(_ context.Context, r control.Request) (any, error) {
			repo, err := b.Add(r.Project)
			if err != nil {
				return nil, err
			}
			changed("")
			return describeProject(repo), nil
		},
		"forget": func(_ context.Context, r control.Request) (any, error) {
			repo, err := b.Named(r.Project)
			if err != nil {
				return nil, err
			}
			defer changed("")
			return nil, b.Remove(repo.ID)
		},
		"sync": func(ctx context.Context, r control.Request) (any, error) {
			repo, err := b.Named(r.Project)
			if err != nil {
				return nil, err
			}
			defer changed("") // a sync that fails may have changed some tasks
			if repo, err = b.Sync(ctx, repo.ID); err != nil {
				return nil, err
			}
			return describeProject(repo), nil
		},
	}
}
