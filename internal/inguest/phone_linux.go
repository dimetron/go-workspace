package inguest

import (
	"bufio"
	"context"
	"encoding/json"
	"io"

	"go-workspace/internal/routing"
)

// PhoneEvent is one line of `go-workspace-guest phone`: the plan is applied, and
// problem says which routes could not be set.
type PhoneEvent struct {
	State   string `json:"state"` // routed
	Problem string `json:"problem,omitempty"`
}

// phoneRoutes applies plans for the phone link. Each line of input is a plan,
// and the routes change at once. When the input ends, the guest's own routes
// come back.
func phoneRoutes(ctx context.Context, in io.Reader, stdout io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	plans := make(chan routing.Plan)
	go func() {
		defer cancel()
		for lines := bufio.NewScanner(in); lines.Scan(); {
			var p routing.Plan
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
			host.plan = p
			if _, err := p.Routes(); err != nil {
				return err
			}
			problem := host.route()
			if up != nil && problem == "" {
				problem = up.Error()
			}
			out.Encode(PhoneEvent{State: "routed", Problem: problem})
		}
	}
}
