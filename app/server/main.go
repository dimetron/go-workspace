//go:build linux

// The server runs workspaces on a Linux machine without a window. The app of a
// Mac uses them through a link, which `go-workspace link create` makes. It needs
// no root, and is a service of the user who installs it.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"go-workspace/app/internal/applog"
	"go-workspace/app/internal/command"
	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/proxy"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/workspace"
	"go-workspace/internal/control"
)

func main() {
	log.SetFlags(0)
	flag.StringVar(&guest.PublishAddr, "publish", guest.PublishAddr,
		"the `address` where ports of the workspaces are open; 0.0.0.0 is every address of this machine, for everybody who reaches it")
	flag.Parse()
	if a, err := netip.ParseAddr(guest.PublishAddr); err != nil || !a.Is4() || flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := serve(); err != nil {
		log.Fatal("go-workspace-server: ", err)
	}
}

func serve() error {
	// Two servers would use the same volumes.
	socket, err := control.Socket()
	if err != nil {
		return err
	}
	only, err := lock(socket + ".lock")
	if err != nil {
		return err
	}
	defer only.Close()
	fmt.Println("go-workspace-server: running")
	applog.Start()

	workspaces, err := workspace.Open()
	if err != nil {
		return err
	}
	dir := filepath.Dir(workspaces.File)
	projects := &project.Projects{Workspaces: workspaces}
	board, err := project.NewBoard(projects, filepath.Join(dir, "projects.json"))
	if err != nil {
		return err
	}
	links, err := remote.NewLinks(dir, projects)
	if err != nil {
		return err
	}
	running := &running{file: filepath.Join(dir, "running.json")}
	workspaces.Emit = func(event string, data any) {
		links.Publish(event, data)
		if s, ok := data.(workspace.State); ok && event == "status" {
			running.note(s.Workspace, s.Status.State)
		}
	}
	before := running.load()
	proxies, err := proxy.New(filepath.Join(dir, "proxies.json"), func(id string) (net.Conn, error) {
		g, err := workspaces.Guest(id)
		if err != nil {
			return nil, err
		}
		return g.BrowserProxy()
	})
	if err != nil {
		return err
	}
	go command.Listen(workspaces, board, links, proxies)
	links.Start()
	for _, w := range workspaces.List() {
		if before[w.ID] {
			go func() {
				if err := workspaces.Start(w.ID, w.Settings); err != nil {
					log.Printf("workspace %s did not start: %v", w.ID, err)
				}
			}()
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	stop() // a second signal ends it at once
	log.Print("go-workspace-server: stopping")
	running.freeze()
	links.Close()
	workspaces.StopAll()
	log.Print("go-workspace-server: stopped")
	return nil
}

// lock fails if another server has the file.
func lock(name string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another go-workspace-server runs already")
	}
	return f, nil
}
