package browser

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"go-workspace/app/internal/project"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/tabs"
)

// Browser opens web pages in Edge. Each workspace has windows of its own, with
// cookies of their own, that load everything over the network of the workspace.
// Pages cannot be in tabs of the app here: its web views have no proxy setting.
type Browser struct {
	Workspaces *workspace.Workspaces
	Remotes    *remote.Remotes
	Projects   *project.Projects
	Window     func() unsafe.Pointer
	Emit       func(event string, data any)

	mu       sync.Mutex
	tabs     map[int]*tab
	gateways map[string]*gateway
}

type tab struct {
	place string
	page  Page
}

const inEdge = "This page is open in Edge, on the network of the workspace."

func (b *Browser) Reset() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tabs = map[int]*tab{}
	return nil
}

// Open creates tab id in a workspace and loads address in it.
func (b *Browser) Open(workspace string, id int, address string) error {
	b.mu.Lock()
	if b.tabs == nil {
		b.tabs = map[int]*tab{}
	}
	b.tabs[id] = &tab{place: workspace}
	b.mu.Unlock()
	if address == "" {
		return nil
	}
	return b.Load(id, address)
}

func (b *Browser) Load(id int, address string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tabs[id]
	if t == nil {
		return errNoTab
	}
	if path.IsAbs(address) || filepath.IsAbs(address) || strings.HasPrefix(address, "file:") {
		return errors.New("pages from files show on a Mac only; Edit shows their text")
	}
	address, err := webAddress(address)
	if err != nil {
		return err
	}
	if err := b.show(t.place, address); err != nil {
		return err
	}
	t.page = Page{URL: address, Title: "Edge", Error: inEdge}
	return nil
}

func (b *Browser) show(place, address string) error {
	g := b.gateways[place]
	if g == nil {
		if _, _, ok := remote.RemoteID(place); !ok {
			if _, err := b.Workspaces.Guest(place); err != nil {
				return err
			}
		}
		var err error
		if g, err = newGateway(func() (net.Conn, error) { return b.Remotes.Proxy(place) }); err != nil {
			return err
		}
		g.password = "" // Edge has no way to give one
		if b.gateways == nil {
			b.gateways = map[string]*gateway{}
		}
		b.gateways[place] = g
	}
	edge, err := findEdge()
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	profile := filepath.Join(cache, "go-workspace", "edge", strings.NewReplacer(":", "_", "/", "_", `\`, "_").Replace(place))
	cmd := exec.Command(edge, "--user-data-dir="+profile, "--proxy-server=socks5://127.0.0.1:"+strconv.Itoa(g.port()),
		"--proxy-bypass-list=<-loopback>", // localhost is the workspace
		"--no-first-run", "--no-default-browser-check", "--new-window", address)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func findEdge() (string, error) {
	for _, dir := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
		name := filepath.Join(dir, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(name); err == nil && dir != "" {
			return name, nil
		}
	}
	return "", errors.New("Edge is not installed")
}

func (b *Browser) State(id int) (Page, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tabs[id]
	if t == nil {
		return Page{}, errNoTab
	}
	return t.page, nil
}

// Do opens the page again if that is asked. Edge has buttons for the rest.
func (b *Browser) Do(id int, action string) error {
	p, err := b.State(id)
	if err != nil || action != "reload" || p.URL == "" {
		return err
	}
	return b.Load(id, p.URL)
}

func (b *Browser) Close(id int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.tabs, id)
	return nil
}

// Answer refuses what a program in a workspace asks for: pages in Edge cannot be read.
func (b *Browser) Answer(context.Context, string, tabs.Request) tabs.Answer {
	return tabs.Answer{Error: "programs can use browser tabs only if the workspace runs on a Mac"}
}

func (b *Browser) OpenWish(int, int) error { return errNoTab }

var errInEdge = errors.New("use the menu of Edge for this")

func (b *Browser) Zoom(int, float64) error                          { return nil }
func (b *Browser) Place(_, _ int, _, _, _, _ float64, _ bool) error { return nil }
func (b *Browser) Find(int, string, bool) (bool, error)             { return false, errInEdge }
func (b *Browser) Pick(int) (string, error)                         { return "", errInEdge }
