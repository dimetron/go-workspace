// Package keychain keeps passwords: in the login keychain of macOS, and in a
// file that only the user can read elsewhere.
package keychain

import (
	"errors"
	"maps"
	"slices"
	"sync"
)

// Store keeps WiFi passwords by network name.
type Store interface {
	Get(ssid string) (string, error)
	Set(ssid, password string) error
	Delete(ssid string) error
	List() ([]string, error)
}

var errNoPassword = errors.New("enter the password of the network")

// Memory keeps passwords while the program runs. It is for tests.
type Memory struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *Memory) Get(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.m[key]; ok {
		return p, nil
	}
	return "", errNoPassword
}

func (m *Memory) Set(key, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]string{}
	}
	m.m[key] = password
	return nil
}

func (m *Memory) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, key)
	return nil
}

func (m *Memory) List() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Sorted(maps.Keys(m.m)), nil
}
