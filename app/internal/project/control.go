package project

import (
	"errors"
	"slices"
	"strings"
)

// Named finds a project by its ID or its address.
func (b *Board) Named(s string) (Repository, error) {
	list := b.Repositories()
	i := slices.IndexFunc(list, func(r Repository) bool { return r.ID == s })
	if i < 0 {
		i = slices.IndexFunc(list, func(r Repository) bool {
			return strings.EqualFold(r.ID, s) || sameRepository(r.Address) == sameRepository(s)
		})
	}
	if i < 0 {
		return Repository{}, errors.New("there is no project " + s)
	}
	return list[i], nil
}
