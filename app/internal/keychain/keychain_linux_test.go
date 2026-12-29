package keychain

import (
	"os"
	"slices"
	"testing"
)

func TestFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	k := Keychain{Service: "test"}
	if _, err := k.Get("a"); err != errNoPassword {
		t.Error(err)
	}
	if err := k.Set("a", "päss"); err != nil {
		t.Fatal(err)
	}
	if p, err := k.Get("a"); p != "päss" || err != nil {
		t.Error(p, err)
	}
	if l, _ := k.List(); !slices.Equal(l, []string{"a"}) {
		t.Error(l)
	}
	name, _ := k.file()
	if i, _ := os.Stat(name); i.Mode().Perm() != 0o600 {
		t.Error(i.Mode())
	}
	if err := k.Delete("a"); err != nil {
		t.Error(err)
	}
	if _, err := k.Get("a"); err != errNoPassword {
		t.Error(err)
	}
}
