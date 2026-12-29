package guest

import (
	"encoding/json"
	"testing"
)

func TestParts(t *testing.T) {
	b := Block{Kind: "k3s", Size: 1000}
	got := parts(b, "/var/lib/rancher", map[string]int64{
		"/var/lib/rancher": 900, "/var/lib/rancher/k3s": 890, "/var/lib/rancher/k3s/agent": 610,
		"/var/lib/rancher/k3s/agent/containerd": 600, "/var/lib/rancher/k3s/server": 200, "/var/lib/docker/volumes": 5,
	})
	want := []struct {
		name string
		size int64
	}{{"Images and pods", 600}, {"Cluster", 200}, {"Other", 100}, {"File system", 100}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, w := range want {
		if got[i].Name != w.name || got[i].Size != w.size || got[i].Kind != "k3s" {
			t.Errorf("%+v, want %v", got[i], w)
		}
	}
	got = parts(Block{Size: 100}, ProjectsInGuest, map[string]int64{"/projects": 90, "/projects/a": 80, "/projects/a/b": 70, "/projects/lost+found": 4})
	if len(got) != 3 || got[0].Name != "a" || got[0].Size != 80 {
		t.Errorf("%+v", got)
	}
	if parts(b, "/var/lib/rancher", nil) != nil {
		t.Error("invented parts of a volume that nobody has looked into")
	}
}

func TestImageParts(t *testing.T) {
	var u usage
	json.Unmarshal([]byte(`{"Images":[{"ID":"sha256:0123456789abcdef","Repository":"<none>","Tag":"<none>","UniqueSize":"2MB"},
		{"ID":"sha256:b","Repository":"a/b","Tag":"1","UniqueSize":"1.5GB"},{"ID":"sha256:b","Repository":"a/b","Tag":"2","UniqueSize":"1.5GB"}],
		"BuildCache":[{"Shared":"false","Size":"3GB"},{"Shared":"true","Size":"9GB"},{"Shared":"false","Size":"512kB"}]}`), &u)
	got := imageParts(Block{Kind: "docker", Size: 5e9}, u)
	if len(got) != 4 || got[0].Name != "Build cache" || got[0].Size != 3000512000 || got[0].Clean != "build-cache" || got[1].Name != "a/b:1" ||
		got[2].Name != "Shared layers and containers" || got[2].Size != 497488000 || got[3].Name != "0123456789ab" {
		t.Errorf("%+v", got)
	}
	if imageParts(Block{Size: 5e9}, usage{}) != nil || imageParts(Block{Size: 1}, u) != nil {
		t.Error("invented parts")
	}
	for s, want := range map[string]int64{"0B": 0, "20.48kB": 20480, "9.984GB": 9984000000, "": 0, "x": 0, "5XB": 0} {
		if got := dockerSize(s); got != want {
			t.Errorf("%s: %d", s, got)
		}
	}
}
