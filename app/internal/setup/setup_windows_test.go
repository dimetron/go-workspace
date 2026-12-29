package setup

import "testing"

func TestNoHypervisor(t *testing.T) {
	for _, c := range []struct {
		arch, machine string
		want          bool
	}{{"arm64", "Parallels International GmbH. Parallels ARM Virtual Machine", true}, {"amd64", "VMware, Inc. VMware20,1", false}, {"arm64", "Microsoft Corporation Surface Pro", false}} {
		if noHypervisor(c.arch, c.machine) != c.want {
			t.Error(c)
		}
	}
}
