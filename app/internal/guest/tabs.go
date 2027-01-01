package guest

import (
	"context"
	"errors"
	"log"

	"go-workspace/internal/tabs"
)

// offerTabs answers the command browser in the guest while p runs.
func (g *Guest) offerTabs(p *Process) {
	if g.Tabs == nil {
		return // there is no window
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	cmd := g.input(ctx, p, helperInGuest, "tabs", tabs.Socket)
	in, err := cmd.StdoutPipe()
	out, perr := cmd.StdinPipe()
	if err = errors.Join(err, perr); err == nil {
		err = cmd.Start()
	}
	if err != nil {
		log.Printf("workspace %s: browser tabs for its programs: %v", g.ID, err)
		return
	}
	err = tabs.Relay(ctx, in, out, g.Tabs)
	stop()
	cmd.Wait()
	select {
	case <-p.done:
	default:
		p.log.Note("the command browser works no more: %v", err)
	}
}
