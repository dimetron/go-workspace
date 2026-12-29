package wificli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
)

// PhoneEvent is one line of `wifi phone`: the plan is applied, and problem
// says which routes could not be set.
type PhoneEvent struct {
	State   string `json:"state"` // routed
	Problem string `json:"problem,omitempty"`
}

// phoneRoutes applies plans for the phone link while WiFi is not connected.
// Each line of input is a plan, and the routes change at once. When the input
// ends, the guest's own routes come back. While `wifi connect` runs, it
// applies the plan itself, and this command must not.
func phoneRoutes(ctx context.Context, args []string, in io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("phone", flag.ContinueOnError)
	if err := parseArgs(fs, args, stderr, 0); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	plans := make(chan Paths)
	go func() {
		defer cancel()
		for lines := bufio.NewScanner(in); lines.Scan(); {
			var p Paths
			if err := json.Unmarshal(lines.Bytes(), &p); err != nil {
				continue
			}
			select {
			case plans <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	host := &hostNetwork{}
	defer host.restore()
	// phone0 has an address from the start, so that the Mac's side answers on it.
	up := host.startPhone()
	out := json.NewEncoder(stdout)
	for {
		select {
		case <-ctx.Done():
			return nil
		case p := <-plans:
			host.paths = p
			if _, err := p.Routes(); err != nil {
				return errors.Join(err)
			}
			problem := host.route()
			if up != nil && problem == "" {
				problem = up.Error()
			}
			out.Encode(PhoneEvent{State: "routed", Problem: problem})
		}
	}
}
