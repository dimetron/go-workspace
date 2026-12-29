//go:build linux

package main

import (
	"encoding/json"
	"log"
	"maps"
	"os"
	"slices"
	"sync"
)

// running remembers which workspaces run, so that they do again after the
// machine or the server has started again.
type running struct {
	file string

	mu     sync.Mutex
	ids    map[string]bool
	frozen bool // the server ends: what stops now was not stopped by anybody
}

func (r *running) load() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = map[string]bool{}
	var list []string
	b, err := os.ReadFile(r.file)
	if err == nil {
		err = json.Unmarshal(b, &list)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Print("which workspaces ran: ", err)
	}
	for _, id := range list {
		r.ids[id] = true
	}
	return maps.Clone(r.ids)
}

func (r *running) note(id, state string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen || state != "running" && state != "stopped" || r.ids[id] == (state == "running") {
		return
	}
	if state == "running" {
		r.ids[id] = true
	} else {
		delete(r.ids, id)
	}
	b, err := json.Marshal(slices.Sorted(maps.Keys(r.ids)))
	if err == nil {
		if err = os.WriteFile(r.file+".tmp", b, 0o600); err == nil {
			err = os.Rename(r.file+".tmp", r.file)
		}
	}
	if err != nil {
		log.Print("which workspaces run: ", err)
	}
}

func (r *running) freeze() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frozen = true
}
