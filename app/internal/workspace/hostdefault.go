package workspace

import (
	"context"

	"go-workspace/app/internal/hostdefault"
)

// --- what the window calls ---

// HostDefault tells which workspace `docker` and `kubectl` on this Mac use.
func (w *Workspaces) HostDefault(ctx context.Context) hostdefault.State { return w.host.State(ctx) }

// SetHostDefault makes `docker` and `kubectl` on this Mac use a workspace while
// its Docker and k3s run, and allows them to. With an empty id they use none.
func (w *Workspaces) SetHostDefault(ctx context.Context, id string) error {
	if id == "" {
		return w.host.Choose("")
	}
	g, err := w.Guest(id)
	if err != nil {
		return err
	}
	for _, service := range []string{"docker", "k3s"} {
		if err := w.SetAccess(ctx, id, service, true); err != nil {
			return err
		}
	}
	if err := w.host.Choose(id); err != nil {
		return err
	}
	if g.Current() != nil {
		_, err = w.AddOns(ctx, id) // updates the Mac too
	}
	return err
}
