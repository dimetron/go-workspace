package workspace

import (
	"context"
	"time"

	"go-workspace/app/internal/guest"
)

// MacInterfaces lists the interfaces of this Mac that a workspace can use as
// its phone link.
func (w *Workspaces) MacInterfaces(ctx context.Context) ([]guest.MacInterface, error) {
	list, err := w.mac.List(ctx)
	if list == nil {
		list = []guest.MacInterface{}
	}
	return list, err
}

// VPN says whether a VPN of this Mac is connected.
func (w *Workspaces) VPN() (guest.VPNState, error) { return guest.VPN() }

// PhoneState says how the phone link of a workspace stands.
func (w *Workspaces) PhoneState(ctx context.Context, id string) (guest.PhoneState, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.PhoneState{}, err
	}
	w.mu.Lock()
	n := w.list[w.index(id)].Net
	network := w.list[w.index(id)].Settings.Network
	w.mu.Unlock()
	return g.PhoneState(ctx, n, network)
}

// --- keeping the Mac's side up to date ---

// Follow looks at the network of the Mac now and then. It gives each running guest
// the new interface when the iPhone is plugged in or out, and the new DNS servers
// when a VPN connects or ends.
func (w *Workspaces) Follow(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		w.mu.Lock()
		guests := make([]*guest.Guest, 0, len(w.guests))
		for _, g := range w.guests {
			guests = append(guests, g)
		}
		w.mu.Unlock()
		for _, g := range guests {
			g.RefreshMac(ctx)
		}
	}
}
