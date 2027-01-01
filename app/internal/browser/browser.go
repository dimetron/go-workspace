//go:build darwin

// Package browser shows web pages in the window, over the network of a workspace.
package browser

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"

	"go-workspace/app/internal/cocoa"
	"go-workspace/app/internal/macshell"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/workspace"
)

// Browser shows web pages in tabs next to the terminals. Each tab is a WebKit
// view of its own on top of the window. Pages come from strangers: the views
// share nothing with the app's own page, have no way to call the app, keep
// nothing on disk, and load everything through the gateway.
type Browser struct {
	Workspaces *workspace.Workspaces
	Remotes    *remote.Remotes
	Projects   *project.Projects
	Window     func() unsafe.Pointer // the NSWindow
	Emit       func(event string, data any)

	wishing sync.Mutex // guards the two below
	wished  int
	wishes  map[int]*wish // by number

	// The fields below belong to the main thread.
	views    map[int]objc.ID
	failures map[objc.ID]string
	placed   map[int]int        // the number of the last Place of each tab
	loads    map[objc.ID]int    // how many pages each tab has shown
	wanted   map[objc.ID]int    // what loads will be when the last address that was asked for is there
	places   map[objc.ID]string // the workspace of each tab, or the Mac itself
	folders  map[objc.ID]folder // the files that a tab may show
	stores   map[string]objc.ID // cookies and proxy of each workspace
	agents   map[int]string     // the workspace of each tab that its programs may use
	delegate objc.ID
	asked    map[objc.ID]context.CancelFunc // the files that are being read
}

// Reset closes all tabs. The app's page calls it when it loads: a page that was
// loaded again knows nothing of the tabs before it.
func (b *Browser) Reset() error {
	return application.InvokeSyncWithError(func() error {
		cocoa.Call(func() {
			for id, view := range b.views {
				b.drop(id, view)
			}
		})
		return nil
	})
}

// Open creates tab id in a workspace and loads address in it.
func (b *Browser) Open(workspace string, id int, address string) error {
	return b.open(workspace, id, address, false)
}

func (b *Browser) open(workspace string, id int, address string, agent bool) error {
	if err := b.reach(workspace, address); err != nil {
		return err
	}
	return application.InvokeSyncWithError(func() (err error) {
		cocoa.Call(func() {
			if b.views[id] != 0 {
				err = errors.New("this tab is open already")
				return
			}
			var view objc.ID
			if view, err = b.newView(workspace, agent); err != nil {
				return
			}
			b.views[id] = view
			b.places[view] = workspace
			if agent {
				b.agents[id] = workspace
			}
			view.Send(cocoa.Sel("setHidden:"), true)
			objc.ID(b.Window()).Send(cocoa.Sel("contentView")).Send(cocoa.Sel("addSubview:"), view)
		})
		if err == nil && address != "" {
			err = b.load(id, address)
		}
		return err
	})
}

// reach checks the way to another Mac itself, which needs its permission. The
// error page of WebKit would not say why it fails.
func (b *Browser) reach(place, address string) error {
	if !onMac(place) || place == macshell.Place || address == "" {
		return nil
	}
	if _, _, file := fileAddress(place, address); file {
		return nil
	}
	c, err := b.Remotes.Proxy(place)
	if err != nil {
		return err
	}
	return c.Close()
}

// Load goes to address in tab id.
func (b *Browser) Load(id int, address string) error {
	place := application.InvokeSyncWithResult(func() string { return b.places[b.views[id]] })
	if err := b.reach(place, address); err != nil {
		return err
	}
	return application.InvokeSyncWithError(func() error { return b.load(id, address) })
}

func (b *Browser) load(id int, address string) error {
	view := b.views[id]
	if view == 0 {
		return errNoTab
	}
	var err error
	if place, path, ok := fileAddress(b.places[view], address); ok && b.agents[id] != "" {
		return errors.New("programs in the workspace can read this tab, so it shows no files; open a tab of your own")
	} else if ok {
		address = b.show(view, place, path)
	} else if b.places[view] == macshell.Place {
		return errors.New("a tab next to the terminals of a Mac shows only its files; open web pages in one of a workspace")
	} else if address, err = webAddress(address); err != nil {
		return err
	}
	cocoa.Call(func() {
		u := cocoa.Class("NSURL").Send(cocoa.Sel("URLWithString:"), cocoa.NsString(address))
		if u == 0 {
			err = errors.New("this address cannot be opened")
			return
		}
		delete(b.failures, view)
		b.wanted[view] = b.loads[view] + 1
		view.Send(cocoa.Sel("loadRequest:"), cocoa.Class("NSURLRequest").Send(cocoa.Sel("requestWithURL:"), u))
	})
	return err
}

// Do runs back, forward, reload or stop in tab id.
func (b *Browser) Do(id int, action string) error {
	if action == "unpick" {
		return b.run(id, `globalThis.goWorkspacePick?.("")`)
	}
	selector, ok := map[string]string{"back": "goBack", "forward": "goForward", "reload": "reload", "stop": "stopLoading"}[action]
	if !ok {
		return errors.New("unknown browser action")
	}
	return b.with(id, func(view objc.ID) {
		delete(b.failures, view)
		view.Send(cocoa.Sel(selector))
	})
}

// Zoom shows the pages of tab id larger or smaller; 1 is their own size.
func (b *Browser) Zoom(id int, factor float64) error {
	if !(factor >= 0.25 && factor <= 5) {
		return errors.New("choose a size from 25% to 500%")
	}
	return b.with(id, func(view objc.ID) { view.Send(cocoa.Sel("setPageZoom:"), factor) })
}

// Place puts tab id at a position in the window, counted from the bottom left
// corner, and shows or hides it. Calls may arrive out of order, so turn counts
// them, and an older one than the last does nothing.
func (b *Browser) Place(id, turn int, x, y, width, height float64, visible bool) error {
	return b.with(id, func(view objc.ID) {
		if turn < b.placed[id] {
			return
		}
		b.placed[id] = turn
		if visible { // else a page that a program reads would have no width
			view.Send(cocoa.Sel("setFrame:"), rect{x, y, width, height})
		}
		view.Send(cocoa.Sel("setHidden:"), !visible)
	})
}

// State describes tab id.
func (b *Browser) State(id int) (p Page, err error) {
	err = b.with(id, func(view objc.ID) {
		if u := view.Send(cocoa.Sel("URL")); u != 0 {
			p.URL = cocoa.GoString(u.Send(cocoa.Sel("absoluteString")))
			if f, ok := b.folders[view]; ok {
				p.File, _ = f.path(p.URL)
			}
		}
		if title := view.Send(cocoa.Sel("title")); title != 0 {
			p.Title = cocoa.GoString(title)
		}
		p.Loading = objc.Send[bool](view, cocoa.Sel("isLoading"))
		p.Back = objc.Send[bool](view, cocoa.Sel("canGoBack"))
		p.Forward = objc.Send[bool](view, cocoa.Sel("canGoForward"))
		p.Error = b.failures[view]
	})
	return p, err
}

// Close closes tab id.
func (b *Browser) Close(id int) error {
	return b.with(id, func(view objc.ID) { b.drop(id, view) })
}

func (b *Browser) drop(id int, view objc.ID) {
	delete(b.views, id)
	delete(b.agents, id)
	delete(b.failures, view)
	delete(b.placed, id)
	delete(b.loads, view)
	delete(b.wanted, view)
	delete(b.places, view)
	delete(b.folders, view)
	view.Send(cocoa.Sel("stopLoading"))
	view.Send(cocoa.Sel("removeFromSuperview"))
	view.Send(cocoa.Sel("release"))
}

func (b *Browser) with(id int, f func(view objc.ID)) error {
	return application.InvokeSyncWithError(func() error {
		view := b.views[id]
		if view == 0 {
			return errNoTab
		}
		cocoa.Call(func() { f(view) })
		return nil
	})
}

type rect struct{ X, Y, Width, Height float64 }

// newView creates a web view that loads from the network of a workspace. The
// views of a workspace share cookies, until the app ends. Those that its programs
// can read share others.
func (b *Browser) newView(workspace string, agent bool) (objc.ID, error) {
	if b.delegate == 0 {
		if err := b.prepare(); err != nil {
			return 0, err
		}
	}
	key := workspace
	if agent {
		key += " programs" // no ID has a space
	}
	store := b.stores[key]
	if store == 0 {
		var err error
		if store, err = b.newStore(workspace); err != nil {
			return 0, err
		}
		b.stores[key] = store
	}
	config := cocoa.Class("WKWebViewConfiguration").Send(cocoa.Sel("new"))
	defer config.Send(cocoa.Sel("release"))
	config.Send(cocoa.Sel("setWebsiteDataStore:"), store)
	config.Send(cocoa.Sel("setURLSchemeHandler:forURLScheme:"), b.delegate, cocoa.NsString(fileScheme))
	// Inspect Element in the menu of a right click.
	config.Send(cocoa.Sel("preferences")).Send(cocoa.Sel("setValue:forKey:"), cocoa.Class("NSNumber").Send(cocoa.Sel("numberWithBool:"), true), cocoa.NsString("developerExtrasEnabled"))
	view := cocoa.Class("WKWebView").Send(cocoa.Sel("alloc")).Send(cocoa.Sel("initWithFrame:configuration:"), rect{0, 0, 1200, 800}, config)
	view.Send(cocoa.Sel("setUIDelegate:"), b.delegate)
	view.Send(cocoa.Sel("setNavigationDelegate:"), b.delegate)
	view.Send(cocoa.Sel("setAllowsBackForwardNavigationGestures:"), true)
	return view, nil
}

func (b *Browser) newStore(workspace string) (objc.ID, error) {
	store := cocoa.Class("WKWebsiteDataStore").Send(cocoa.Sel("nonPersistentDataStore"))
	if workspace == macshell.Place { // only the user's own files, as in Safari
		return store.Send(cocoa.Sel("retain")), nil
	}
	target := func() (net.Conn, error) { return b.Remotes.Proxy(workspace) }
	if _, _, ok := remote.RemoteID(workspace); !ok {
		if _, err := b.Workspaces.Guest(workspace); err != nil {
			return 0, err
		}
	}
	// Without the proxy, pages would load over the Mac's own network.
	if !objc.Send[bool](store, cocoa.Sel("respondsToSelector:"), cocoa.Sel("setProxyConfigurations:")) {
		return 0, errors.New("the browser needs macOS 14 or newer")
	}
	gateway, err := newGateway(target)
	if err != nil {
		return 0, err
	}
	proxy, err := proxyConfiguration(gateway)
	if err != nil {
		gateway.listener.Close()
		return 0, err
	}
	store.Send(cocoa.Sel("setProxyConfigurations:"), cocoa.Class("NSArray").Send(cocoa.Sel("arrayWithObject:"), proxy))
	return store.Send(cocoa.Sel("retain")), nil
}

func (b *Browser) prepare() error {
	if _, err := purego.Dlopen("/System/Library/Frameworks/WebKit.framework/WebKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		return err
	}

	failed := func(_ objc.ID, _ objc.SEL, view, _, failure objc.ID) {
		const cancelled, interrupted = -999, 102 // by the user, or by a download
		const badURL = -1000                     // what WebKit makes of a proxy that cannot connect
		switch objc.Send[int](failure, cocoa.Sel("code")) {
		case cancelled, interrupted:
		case badURL:
			b.failures[view] = "This site cannot be reached. Check the address and the network."
		default:
			b.failures[view] = cocoa.GoString(failure.Send(cocoa.Sel("localizedDescription")))
		}
	}
	delegate, err := objc.RegisterClass("GoWorkspaceBrowserDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: cocoa.Sel("webView:didStartProvisionalNavigation:"), Fn: func(_ objc.ID, _ objc.SEL, view, _ objc.ID) { delete(b.failures, view) }},
		{Cmd: cocoa.Sel("webView:didCommitNavigation:"), Fn: func(_ objc.ID, _ objc.SEL, view, _ objc.ID) { b.loads[view]++ }},
		{Cmd: cocoa.Sel("webView:didFailProvisionalNavigation:withError:"), Fn: failed},
		{Cmd: cocoa.Sel("webView:didFailNavigation:withError:"), Fn: failed},
		{Cmd: cocoa.Sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, view objc.ID) {
			b.loads[view]++
			b.failures[view] = "The page crashed. Reload it to try again."
		}},
		// Links that ask for a new window open in the same tab.
		{Cmd: cocoa.Sel("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"),
			Fn: func(_ objc.ID, _ objc.SEL, view, _, action, _ objc.ID) objc.ID {
				view.Send(cocoa.Sel("loadRequest:"), action.Send(cocoa.Sel("request")))
				return 0
			}},
		{Cmd: cocoa.Sel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: b.decide},
		{Cmd: cocoa.Sel("webView:startURLSchemeTask:"), Fn: b.startFile},
		{Cmd: cocoa.Sel("webView:stopURLSchemeTask:"), Fn: b.stopFile},
	})
	if err != nil {
		return err
	}
	b.delegate = objc.ID(delegate).Send(cocoa.Sel("new"))
	b.stores, b.views, b.failures, b.placed = map[string]objc.ID{}, map[int]objc.ID{}, map[objc.ID]string{}, map[int]int{}
	b.loads, b.wanted, b.agents = map[objc.ID]int{}, map[objc.ID]int{}, map[int]string{}
	b.places, b.folders, b.asked = map[objc.ID]string{}, map[objc.ID]folder{}, map[objc.ID]context.CancelFunc{}
	return nil
}

var network struct {
	once     sync.Once
	err      error
	endpoint func(host, port string) uintptr
	create   func(endpoint uintptr) uintptr
	login    func(config uintptr, user, password string)
}

func proxyConfiguration(g *gateway) (objc.ID, error) {
	n := &network
	n.once.Do(func() {
		var lib uintptr
		if lib, n.err = purego.Dlopen("/System/Library/Frameworks/Network.framework/Network", purego.RTLD_LAZY|purego.RTLD_GLOBAL); n.err != nil {
			return
		}
		purego.RegisterLibFunc(&n.endpoint, lib, "nw_endpoint_create_host")
		purego.RegisterLibFunc(&n.create, lib, "nw_proxy_config_create_socksv5")
		purego.RegisterLibFunc(&n.login, lib, "nw_proxy_config_set_username_and_password")
	})
	if n.err != nil {
		return 0, n.err
	}
	config := n.create(n.endpoint("127.0.0.1", strconv.Itoa(g.port())))
	if config == 0 {
		return 0, errors.New("cannot set up the browser's proxy")
	}
	n.login(config, proxyUser, g.password)
	return objc.ID(config), nil
}
