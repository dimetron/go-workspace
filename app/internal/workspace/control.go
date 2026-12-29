// Package workspace manages the list of workspaces, with a guest and settings for
// each. The window calls the methods of Workspaces.
package workspace

import (
	"errors"
	"slices"
	"strings"
)

// Named finds a workspace by its ID, or by its name in any case.
func (w *Workspaces) Named(s string) (Workspace, error) {
	list := w.List()
	i := slices.IndexFunc(list, func(o Workspace) bool { return o.ID == s })
	if i < 0 {
		i = slices.IndexFunc(list, func(o Workspace) bool { return strings.EqualFold(o.Name, s) })
	}
	if i < 0 {
		return Workspace{}, errors.New("there is no workspace " + s)
	}
	return list[i], nil
}
