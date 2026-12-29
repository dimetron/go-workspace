package guest

import (
	"testing"
)

func TestProjectDir(t *testing.T) {
	for in, want := range map[string]string{"app": "/projects/app", "..": "/root", "": "/root", "a/b": "/root", "-x": "/root"} {
		if got := Workdir(in); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}
