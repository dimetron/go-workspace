// screenshots takes the pictures of the docs: the page of the app in a Chrome
// without a window, with the made-up data of demo.js in place of the app.
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed demo.js
var demo []byte

// shots are the names of the pictures, and what demo.js opens for each.
var shots = [][2]string{
	{"workspaces", "view=desk"},
	{"projects", "view=projects"},
	{"containers", "view=addons"},
	{"ports", "view=addons&sheet=Kubernetes&part=Ports"},
	{"network", "view=network&sheet=Interfaces"},
	{"rules", "view=netrules"},
	{"evidence", "view=netrules&pick=3&page=program"},
	{"domain", "view=netrules&pick=4&host=controlplane&domain=allow&page=rules"},
	{"resources", "view=resources&tab=sum-disk"},
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: screenshots PAGE-FOLDER PICTURE-FOLDER")
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func run(page, out string) error {
	chrome := os.Getenv("CHROME")
	if chrome == "" {
		chrome = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/wails/runtime.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(demo)
	})
	mux.Handle("/", http.FileServer(http.Dir(page)))
	go http.Serve(l, mux)
	profile, err := os.MkdirTemp("", "screenshots-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(profile)
	for _, s := range shots {
		file, err := filepath.Abs(filepath.Join(out, s[0]+".png"))
		if err != nil {
			return err
		}
		os.Remove(file) // Chrome says nothing when it writes none
		b, err := exec.Command(chrome, "--headless", "--disable-gpu", "--hide-scrollbars", "--user-data-dir="+profile,
			"--window-size=1280,800", "--force-device-scale-factor=2", "--virtual-time-budget=9000",
			"--screenshot="+file, fmt.Sprintf("http://%s/?%s", l.Addr(), s[1])).CombinedOutput()
		if _, missing := os.Stat(file); err != nil || missing != nil {
			return fmt.Errorf("%s: %w\n%s", s[0], errors.Join(err, missing), b)
		}
		fmt.Println(file)
	}
	return nil
}
