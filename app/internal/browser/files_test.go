//go:build darwin

package browser

import "testing"

func TestFileAddress(t *testing.T) {
	for _, c := range []struct {
		place, address, where, path string
		ok                          bool
	}{
		{"main", "/projects/a/x.html", "main", "/projects/a/x.html", true},
		{"work:main", " /root/../etc/x ", "work:main", "/etc/x", true},
		{"main", "file:///Users/u/a%20b.html", "@mac", "/Users/u/a b.html", true},
		{"work:@mac", "file:///home/u/x", "work:@mac", "/home/u/x", true},
		{"main", "file://server/share/x", "", "", false},
		{"main", "file:x", "", "", false},
		{"main", "example.com", "", "", false},
		{"main", "http://a/b", "", "", false},
	} {
		where, path, ok := fileAddress(c.place, c.address)
		if where != c.where || path != c.path || ok != c.ok {
			t.Errorf("%s %s: %s %s %v", c.place, c.address, where, path, ok)
		}
	}
}

// A page gets nothing from outside its folder, whatever it asks for.
func TestFolder(t *testing.T) {
	f := folder{"main", rootOf("main", "/projects/a/docs/x.html"), "k"}
	for address, want := range map[string]string{
		"workspace-file://k/docs/x.html":       "/projects/a/docs/x.html",
		"workspace-file://k/../../etc/passwd":  "/projects/a/etc/passwd",
		"workspace-file://k/%2e%2e/%2e%2e/etc": "/projects/a/etc",
		"workspace-file://k/a%2f..%2f..%2fb":   "/projects/a/b",
		"workspace-file://other/x":             "",
		"https://k/x":                          "",
	} {
		if got, _ := f.path(address); got != want {
			t.Errorf("%s: %q", address, got)
		}
	}
	for file, want := range map[string]string{"/projects/a": "/projects", "/root/x": "/root", "/projects/a/b/c": "/projects/a"} {
		if got := rootOf("main", file); got != want {
			t.Errorf("%s: %q", file, got)
		}
	}
	if got := rootOf("@mac", "/projects/a/b/c"); got != "/projects/a/b" {
		t.Error(got)
	}
	if h := headers("work:@mac", "text/html; charset=utf-8"); h["Content-Security-Policy"] == "" {
		t.Error("a page of the Mac can read the files around it")
	}
	if h := headers("main", "text/html; charset=utf-8"); h["Content-Security-Policy"] != "" {
		t.Error(h)
	}
}
