package main

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing/fstest"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"

	"go-workspace/app/internal/applog"
	"go-workspace/app/internal/browser"
	"go-workspace/app/internal/command"
	"go-workspace/app/internal/files"
	"go-workspace/app/internal/keychain"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/proxy"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/setup"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/profile"
)

//go:embed frontend
var frontend embed.FS

// instance names the app that may run only once. A test of the whole app sets
// another name with -ldflags, and HOME, to run beside the one in use.
var instance = "go-workspace"

func main() {
	applog.Start()
	assets, err := fs.Sub(frontend, "frontend")
	if err == nil {
		assets, err = localWords(assets)
	}
	if err != nil {
		log.Fatal(err)
	}
	workspaces, err := workspace.Open()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Dir(workspaces.File) // for the settings
	serveProfiles(workspaces)            // before a guest starts, which must not reach them
	projects := &project.Projects{Workspaces: workspaces}
	board, err := project.NewBoard(projects, filepath.Join(dir, "projects.json"))
	if err != nil {
		log.Fatal(err)
	}
	remotes, err := remote.NewRemotes(workspaces, filepath.Join(dir, "remotes.json"), keychain.Keychain{Service: workspace.AppName + " links", Label: "Link in go-workspace"})
	if err != nil {
		log.Fatal(err)
	}
	needs := setup.New(dir)
	links, err := remote.NewLinks(dir, projects)
	if err != nil {
		log.Fatal(err)
	}
	proxies, err := proxy.New(filepath.Join(dir, "proxies.json"), remotes.Proxy)
	if err != nil {
		log.Fatal(err)
	}
	var window *application.WebviewWindow
	browser := &browser.Browser{Workspaces: workspaces, Remotes: remotes, Projects: projects, Window: func() unsafe.Pointer { return window.NativeWindow() }}
	workspaces.Tabs = browser.Answer
	app := application.New(application.Options{
		Name:        "go-workspace",
		Description: "Linux workspaces with projects and containers",
		Services: []application.Service{
			application.NewService(workspaces), application.NewService(browser), application.NewService(projects),
			application.NewService(board), application.NewService(remotes), application.NewService(links),
			application.NewService(proxies), application.NewService(&files.Mac{}), application.NewService(needs),
		},
		Assets: application.AssetOptions{
			Handler:        application.BundledAssetFileServer(assets),
			DisableLogging: true,
		},
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		OnShutdown: func() { links.Close(); remotes.Close(); workspaces.StopAll() },
		// Two apps would use the same volumes. The second one ends in New.
		SingleInstance: &application.SingleInstanceOptions{UniqueID: instance, OnSecondInstanceLaunch: func(application.SecondInstanceData) {
			if window != nil {
				window.Restore()
				window.Focus()
			}
		}},
	})
	go workspaces.Follow(context.Background())
	app.HandleStream("terminal", func(c *application.StreamConn) {
		defer c.Close()
		if err := remotes.Terminal(c); err != nil {
			c.Send([]byte("\r\n" + err.Error() + "\r\n"))
		}
	})
	app.Menu.Set(appMenu(app))
	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "go-workspace",
		Width:            1180,
		Height:           720,
		MinWidth:         760,
		MinHeight:        420,
		URL:              "/",
		BackgroundColour: application.NewRGB(20, 23, 28),
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 52,
		},
		UseApplicationMenu: true, // on Windows, where each window has its menu
	})
	updateMenu := addMenuBarIcon(app, workspaces, window)
	remotes.Emit = func(event string, data any) { app.Event.Emit(event, data) }
	links.Emit, browser.Emit = remotes.Emit, remotes.Emit
	workspaces.Emit = func(event string, data any) {
		app.Event.Emit(event, data)
		links.Publish(event, data)
		if event != "traffic" {
			go updateMenu() // the caller may hold a lock that the menu needs
		}
	}
	// One question or choice at a time comes from a program outside, so the app
	// has to come to the front.
	workspaces.Ask = func(workspace, folder string) bool {
		answer := make(chan bool, 1)
		window.Focus()
		d := app.Dialog.Question().SetTitle("Share this folder with " + workspace + "?").
			SetMessage(folder + "\n\nA container needs it. Every program in the workspace can then read and change its files, also those with passwords. You can end this in the workspace settings.")
		no := d.AddButton("Don't Share")
		no.OnClick(func() { answer <- false })
		yes := d.AddButton("Share")
		yes.OnClick(func() { answer <- true })
		d.SetDefaultButton(yes).SetCancelButton(no).Show()
		return <-answer
	}
	workspaces.Choose = func() (string, error) {
		return app.Dialog.OpenFile().SetTitle("Share a folder").SetButtonText("Share").CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(true).PromptForSingleSelection()
	}
	workspaces.Save = func(title, name string) (string, error) {
		return app.Dialog.SaveFile().SetMessage(title).SetFilename(name).SetButtonText("Export").CanCreateDirectories(true).PromptForSingleSelection()
	}
	go command.Listen(workspaces, board, links, proxies)
	links.Start()
	remotes.ConnectAll()
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

const onMac = runtime.GOOS == "darwin"

// localWords gives the page the words and shortcuts of this system. It is
// written for a Mac.
func localWords(page fs.FS) (fs.FS, error) {
	if onMac {
		return page, nil
	}
	words := strings.NewReplacer("this Mac", "this PC", "This Mac", "This PC", "⇧⌘", "Ctrl+Shift+Alt+", "⌘ Return", "Ctrl Return", "⌘", "Ctrl+Shift+")
	out := fstest.MapFS{}
	err := fs.WalkDir(page, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(page, path)
		if err != nil {
			return err
		}
		if kind := filepath.Ext(path); (kind == ".js" || kind == ".html") && !strings.HasPrefix(path, "vendor/") {
			b = []byte(words.Replace(string(b)))
		}
		out[path] = &fstest.MapFile{Data: b, Mode: 0o444}
		return nil
	})
	return out, err
}

// serveProfiles offers the Go profiles of the app and of each running workspace
// to programs on this Mac. GO_WORKSPACE_PPROF is another address, or "off".
func serveProfiles(workspaces *workspace.Workspaces) {
	address := cmp.Or(os.Getenv("GO_WORKSPACE_PPROF"), "127.0.0.1:6060")
	if address == "off" {
		return
	}
	l, err := profile.Serve(address, func(id string) (string, error) {
		g, err := workspaces.Guest(id)
		if err != nil {
			return "", err
		}
		p := g.Current()
		if p == nil {
			return "", errors.New("the workspace does not run")
		}
		return p.ProfileSocket(), nil
	})
	if err != nil {
		log.Print("profiles: ", err) // the app works without them
		return
	}
	log.Printf("profiles: http://%s/debug/pprof/, of a workspace: http://%[1]s/workspace/ID/debug/pprof/", l.Addr())
}

// appMenu is the default menu, but its shortcuts are about the tab in front:
// the default ones reload the page of the app itself, enlarge only that page,
// and close the window, which ends the app.
func appMenu(app *application.App) *application.Menu {
	tab := func(menu *application.Menu, label, key, event string) {
		if !onMac && strings.HasPrefix(key, "CmdOrCtrl+") {
			key = "Ctrl+Shift+" + strings.TrimPrefix(key, "CmdOrCtrl+") // a shell needs Ctrl itself
		}
		menu.Add(label).SetAccelerator(key).OnClick(func(*application.Context) { app.Event.Emit(event) })
	}
	menu := app.NewMenu()
	if onMac {
		menu.AddRole(application.AppMenu)
	}
	file := menu.AddSubmenu("File")
	tab(file, "Open File…", "CmdOrCtrl+P", "open-file")
	tab(file, "Save", "CmdOrCtrl+S", "save-tab")
	file.AddSeparator()
	tab(file, "Close Tab", "CmdOrCtrl+W", "close-tab")
	if onMac { // else its Ctrl+C would never get to a program in the terminal
		menu.AddRole(application.EditMenu) // makes copy and paste work in the terminal
	}
	view := menu.AddSubmenu("View")
	tab(view, "Reload Page", "CmdOrCtrl+R", "reload-tab")
	tab(view, "Find in Tab", "CmdOrCtrl+F", "find-tab")
	tab(view, "Address", "CmdOrCtrl+L", "address-tab")
	view.AddSeparator()
	tab(view, "Actual Size", "CmdOrCtrl+0", "zoom-reset")
	tab(view, "Zoom In", "CmdOrCtrl+plus", "zoom-in")
	tab(view, "Zoom Out", "CmdOrCtrl+-", "zoom-out")
	view.AddSeparator()
	view.AddRole(application.ToggleFullscreen)
	menu.AddRole(application.WindowMenu)
	return menu
}
