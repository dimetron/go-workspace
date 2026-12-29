//go:build !darwin

package keychain

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Keychain stores passwords in a file of its own for each service, see seal.
type Keychain struct{ Service, Label string }

var fileLock sync.Mutex

func (k Keychain) file() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "go-workspace", "passwords", k.Service+".json"), err
}

func (k Keychain) read() (map[string]string, error) {
	name, err := k.file()
	if err != nil {
		return nil, err
	}
	all := map[string]string{}
	b, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err == nil {
		b, err = open(b)
	}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	return all, err
}

func (k Keychain) change(edit func(map[string]string)) error {
	fileLock.Lock()
	defer fileLock.Unlock()
	all, err := k.read()
	if err != nil {
		return err
	}
	edit(all)
	name, err := k.file()
	if err != nil {
		return err
	}
	b, err := json.Marshal(all)
	if err == nil {
		b, err = seal(b)
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(name+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(name+".tmp", name)
}

func (k Keychain) Get(key string) (string, error) {
	fileLock.Lock()
	defer fileLock.Unlock()
	all, err := k.read()
	if p, ok := all[key]; ok || err != nil {
		return p, err
	}
	return "", errNoPassword
}

func (k Keychain) Set(key, password string) error {
	return k.change(func(all map[string]string) { all[key] = password })
}

func (k Keychain) Delete(key string) error {
	return k.change(func(all map[string]string) { delete(all, key) })
}

func (k Keychain) List() ([]string, error) {
	fileLock.Lock()
	defer fileLock.Unlock()
	all, err := k.read()
	return slices.Sorted(maps.Keys(all)), err
}
