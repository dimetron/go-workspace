package workspace

import (
	"context"

	"go-workspace/app/internal/guest"
)

// SetIdentity switches the use of the user's keys and settings, at once and
// for later starts.
func (w *Workspaces) SetIdentity(ctx context.Context, id string, on bool) (guest.Identity, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Identity{}, err
	}
	w.mu.Lock()
	i := w.index(id)
	if i < 0 {
		w.mu.Unlock()
		return guest.Identity{}, ErrNoWorkspace
	}
	w.list[i].Identity = on
	config := w.list[i].SSHConfig
	err = w.save()
	w.mu.Unlock()
	if err != nil {
		return guest.Identity{}, err
	}
	return g.Lend(ctx, on, config), nil
}

// SetSSHConfig decides whether the workspace also gets a copy of ~/.ssh/config,
// at once and for later starts. It has one only while it may use the keys.
func (w *Workspaces) SetSSHConfig(ctx context.Context, id string, on bool) (guest.Identity, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Identity{}, err
	}
	w.mu.Lock()
	i := w.index(id)
	if i < 0 {
		w.mu.Unlock()
		return guest.Identity{}, ErrNoWorkspace
	}
	w.list[i].SSHConfig = on
	identity := w.list[i].Identity
	err = w.save()
	w.mu.Unlock()
	if err != nil {
		return guest.Identity{}, err
	}
	return g.Lend(ctx, identity, on), nil
}

// Identity says what the workspace uses now.
func (w *Workspaces) Identity(id string) (guest.Identity, error) {
	g, err := w.Guest(id)
	if err != nil {
		return guest.Identity{}, err
	}
	return g.Lent(), nil
}
