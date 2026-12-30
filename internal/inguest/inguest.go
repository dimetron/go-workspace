// Package inguest is the part of go-workspace that runs inside the Linux guest,
// as /usr/local/bin/go-workspace-guest. The app starts its commands.
package inguest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"go-workspace/internal/addons"
)

const usage = `usage: go-workspace-guest COMMAND

  addons VERSION
          print the state of Docker, k3s, the registry of this version and
          Tailscale as JSON, for the command addon
  agent SOCKET
          offer the SSH agent of the Mac on a Unix socket; the app is at the
          other end of the input and output
  phone   route addresses through phone0, the link to the phone, until the
          input ends; reads one JSON plan on each line
  proxy SOCKET
          serve a SOCKS5 proxy on a Unix socket, for browser tabs and ports
`

// Main runs one command and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	wants := map[string]int{"addons": 1, "agent": 1, "phone": 0, "proxy": 1, "help": 0}
	if len(args) > 0 {
		if n, known := wants[args[0]]; !known || len(args) != 1+n {
			args = nil
		}
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "addons":
		err = json.NewEncoder(stdout).Encode(addons.Guest(args[1]).Read(ctx))
	case "agent":
		err = agent(ctx, args[1])
	case "phone":
		err = phoneRoutes(ctx, os.Stdin, stdout)
	case "proxy":
		err = proxy(ctx, args[1], stdout)
	case "help":
		fmt.Fprint(stdout, usage)
	}
	if err != nil {
		fmt.Fprintln(stderr, "go-workspace-guest:", err)
		return 1
	}
	return 0
}

var errGuestOnly = errors.New("this works only inside the Linux guest")
