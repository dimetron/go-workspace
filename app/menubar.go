package main

import (
	_ "embed"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/workspace"
)

// menubar.png is the output of `go run ./icon 44 menubar`. macOS uses only its
// shape, and colours it to match the menu bar.
//
//go:embed menubar.png
var menuBarIcon []byte

// trayIcon is the output of `go run ./icon 32`, in colour, for Windows.
//
//go:embed tray.png
var trayIcon []byte

// addMenuBarIcon shows the state of all workspaces in the Mac's menu bar. The
// caller must call update after each change.
func addMenuBarIcon(app *application.App, w *workspace.Workspaces, window application.Window) (update func()) {
	menu := app.NewMenu()
	var filling sync.Mutex
	fill := func() {
		filling.Lock()
		defer filling.Unlock()
		menu.Clear()
		menu.Add("Show go-workspace").OnClick(func(*application.Context) {
			window.UnMinimise()
			window.Show().Focus()
		})
		menu.AddSeparator()
		for _, s := range w.List() {
			g, err := w.Guest(s.ID)
			if err != nil {
				continue // deleted in the meantime
			}
			status, wifi := g.Status(), g.WiFi()
			item := menu.AddSubmenu(menuTitle(s.Name, status, wifi))
			if status.State == "stopped" {
				item.Add("Start").OnClick(func(*application.Context) {
					go w.Start(s.ID, s.Settings) // a failure shows in the window
				})
			} else {
				switch status.State {
				case "running":
					item.Add("Pause").OnClick(func(*application.Context) { go w.Pause(s.ID) })
				case "paused":
					item.Add("Resume").OnClick(func(*application.Context) { go w.Resume(s.ID) })
				}
				item.Add("Stop").OnClick(func(*application.Context) { go w.Stop(s.ID) })
			}
		}
		menu.AddSeparator()
		menu.Add("Quit go-workspace").OnClick(func(*application.Context) { app.Quit() })
		menu.Update()
	}
	fill()
	icon := app.SystemTray.New()
	if onMac {
		icon.SetTemplateIcon(menuBarIcon)
	} else {
		icon.SetIcon(trayIcon)
	}
	icon.SetTooltip("go-workspace")
	icon.SetMenu(menu)
	return fill
}

// menuTitle describes a workspace in one line.
func menuTitle(name string, s guest.Status, f guest.WiFi) string {
	title := name + ": " + s.State
	if s.State == "running" && f.State == "connected" {
		title += ", WiFi " + f.SSID
	}
	return title
}
