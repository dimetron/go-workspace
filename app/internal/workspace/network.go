package workspace

import (
	"context"

	"go-workspace/app/internal/guest"
)

// Interfaces lists the links, routes and DNS servers of a running workspace.
func (w *Workspaces) Interfaces(ctx context.Context, id string) (guest.Interfaces, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Interfaces{}, err
	}
	return g.Interfaces(ctx)
}

// Resolve looks a name up as the programs in the workspace do.
func (w *Workspaces) Resolve(ctx context.Context, id, name string) ([]guest.Address, error) {
	g, err := w.Guest(id)
	if err != nil {
		return nil, err
	}
	return g.Resolve(ctx, name)
}

// SetNet changes how a workspace uses its networks.
func (w *Workspaces) SetNet(id string, n guest.Net) error {
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	if n, err = n.Checked(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	i := w.index(id)
	if i < 0 {
		return ErrNoWorkspace
	}
	before := w.list[i].Net
	w.list[i].Net = n
	if err := w.save(); err != nil {
		w.list[i].Net = before
		return err
	}
	return g.SetNet(n)
}

// Traffic lists the programs of a workspace and the hosts they connected to.
func (w *Workspaces) Traffic(id string) (guest.Traffic, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Traffic{}, err
	}
	return g.ListTraffic(), nil
}

// TrafficHistory lists the connections of a workspace minute by minute.
func (w *Workspaces) TrafficHistory(id string) ([]guest.Moment, error) {
	g, err := w.Guest(id)
	if err != nil {
		return nil, err
	}
	return g.History(), nil
}

// ClearTraffic empties the list and the history. Rules stay.
func (w *Workspaces) ClearTraffic(id string) error {
	g, err := w.Guest(id)
	if err == nil {
		g.ClearTraffic()
	}
	return err
}
