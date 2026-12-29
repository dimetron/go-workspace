package keychain

import (
	"os"
	"slices"
	"testing"
)

// Uses the real keychain, under a service name of its own.
func TestKeychain(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_KEYCHAIN") == "" {
		t.Skip("set GO_WORKSPACE_KEYCHAIN=1 to use the login keychain")
	}
	k := Keychain{"go-workspace-test", "test"}
	defer k.Delete("net ü")
	if _, err := k.Get("net ü"); err != errNoPassword {
		t.Fatalf("before: %v", err)
	}
	for _, p := range []string{"first pass", "second päss"} {
		if err := k.Set("net ü", p); err != nil {
			t.Fatal(err)
		}
		if got, err := k.Get("net ü"); got != p || err != nil {
			t.Errorf("got %q %v, want %q", got, err, p)
		}
	}
	if l, err := k.List(); err != nil || !slices.Equal(l, []string{"net ü"}) {
		t.Errorf("list: %q %v", l, err)
	}
	if err := k.Delete("net ü"); err != nil {
		t.Error(err)
	}
	if l, err := k.List(); err != nil || len(l) != 0 {
		t.Errorf("list after delete: %q %v", l, err)
	}
}
