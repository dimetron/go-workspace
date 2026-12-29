package project

import (
	"slices"
	"testing"
)

func TestCloneSource(t *testing.T) {
	for in, want := range map[string][2]string{
		"golang/go":                    {"https://github.com/golang/go", "go"},
		" https://a.example/x/y.git/ ": {"https://a.example/x/y.git", "y"},
		"git@github.com:a/b.git":       {"git@github.com:a/b.git", "b"},
		"ssh://git@a.example:22/x/z":   {"ssh://git@a.example:22/x/z", "z"},
		"ext::sh -c id":                {},
		"--upload-pack=x":              {},
		"/etc":                         {},
		"https://a.example/x/..":       {},
		"":                             {},
	} {
		source, name, err := cloneSource(in)
		if source != want[0] || name != want[1] || (err == nil) != (want[0] != "") {
			t.Errorf("%q: %q %q %v", in, source, name, err)
		}
	}
}

func TestParseProjects(t *testing.T) {
	got := parseProjects("app\x00main\x00\x00app--fix\x00fix\x00/projects/app/.git\x00lost+found\x00\x00\x00odd\x00x\x00/elsewhere/r/.git\x00")
	want := []Project{{"app", "main", ""}, {"app--fix", "fix", "app"}, {"odd", "x", ""}}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestParseFiles(t *testing.T) {
	got := parseFiles("b.txt\x00.git/\x00src/\x00A\nname\x00")
	if len(got) != 3 || got[0] != (Entry{Name: "src", Dir: true}) || got[1].Name != "A\nname" {
		t.Errorf("%+v", got)
	}
}

func TestParseStatus(t *testing.T) {
	c := parseStatus("# branch.oid abc\x00# branch.head main\x00# branch.ab +2 -1\x00" +
		"1 .M N... 100644 100644 100644 a b with space.txt\x001 A. N... 0 100644 100644 a b new.go\x001 .D N... 1 1 0 a b gone\x00" +
		"2 R. N... 1 1 1 a b R100 to.go\x00from.go\x00u UU N... 1 1 1 1 a b c both.go\x00? dir/untracked\x00")
	want := []Change{{"with space.txt", "M"}, {"new.go", "A"}, {"gone", "D"}, {"to.go", "R"}, {"both.go", "C"}, {"dir/untracked", "U"}}
	if c.Branch != "main" || c.Ahead != 2 || c.Behind != 1 || len(c.Files) != len(want) {
		t.Fatalf("%+v", c)
	}
	for i := range want {
		if c.Files[i] != want[i] {
			t.Errorf("got %v, want %v", c.Files[i], want[i])
		}
	}
}

func TestParseRemote(t *testing.T) {
	for in, want := range map[string][2]string{
		"https://github.com/a/b.git":        {"github.com", "a/b"},
		"git@github.com:a/b.git":            {"github.com", "a/b"},
		"ssh://git@gitlab.example:22/g/s/p": {"gitlab.example", "g/s/p"},
		"https://github.com/a/b --web":      {"github.com", ""},
		"https://github.com/-R/x":           {"github.com", ""},
		"/some/folder":                      {"", ""},
	} {
		if h, r := parseRemote(in); h != want[0] || r != want[1] {
			t.Errorf("%s: %q %q", in, h, r)
		}
	}
}

func TestParseReviews(t *testing.T) {
	r, err := parsePR([]byte(`{"number":7,"title":"T","state":"OPEN","isDraft":true,"url":"u","reviewDecision":"APPROVED","statusCheckRollup":[{"name":"a","status":"COMPLETED","conclusion":"SUCCESS"},{"context":"b","state":"FAILURE"},{"name":"c","status":"IN_PROGRESS","conclusion":""}]}`))
	if err != nil || r.State != "draft" || r.Review != "Approved" || len(r.Checks) != 3 ||
		r.Checks[0].State != "passed" || r.Checks[1] != (Check{"b", "failed"}) || r.Checks[2].State != "running" {
		t.Errorf("%+v %v", r, err)
	}
	r, err = parseMR([]byte(`{"iid":3,"title":"T","state":"opened","web_url":"u","head_pipeline":{"id":9,"status":"failed"}}`))
	if err != nil || r.State != "open" || r.Number != 3 || r.Checks[0] != (Check{"Pipeline 9", "failed"}) {
		t.Errorf("%+v %v", r, err)
	}
}

func TestOtherAddress(t *testing.T) {
	for in, want := range map[string]string{
		"git@example.com:owner/name.git": "https://example.com/owner/name.git",
		"https://example.com/owner/name": "git@example.com:owner/name",
		"https://me:x@example.com/a/b":   "",
		"me@host:dir":                    "",
	} {
		if got := otherAddress(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestListening(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue
   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000
   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000
   2: 0100007F:C350 0100007F:1F90 01 00000000:00000000 00:00000000
   3: 23002A0A:22B8 00000000:0000 0A 00000000:00000000 00:00000000
   4: 00000000:1538 00000000:0000 0A 00000000:00000000 00:00000000
   5: 0100007F:2809 00000000:0000 0A 00000000:00000000 00:00000000
   0: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 0`
	if got := listening(table); !slices.Equal(got, []int{3000, 8080}) {
		t.Error(got)
	}
}

func TestInGuest(t *testing.T) {
	for _, c := range []struct{ name, file, want string }{
		{"a", "b/c", "/projects/a/b/c"}, {"a", "", "/projects/a"}, {"", "x", "/root/x"}, {"", "/etc/hosts", "/etc/hosts"},
	} {
		if got, err := inGuest(c.name, c.file); err != nil || got != c.want {
			t.Error(got, err, c.want)
		}
	}
	if _, err := inGuest("../etc", "passwd"); err == nil {
		t.Error("took a name that leaves the folder")
	}
}

func TestToDelete(t *testing.T) {
	for _, c := range []struct{ project, file, want string }{
		{"p", "a/b", "/projects/p/a/b"}, {"p", "", ""}, {"p", ".", ""}, {"p", "a/..", ""}, {"p", "../q", ""}, {"p", "../p2/x", ""},
		{"", "x", "/root/x"}, {"", "", ""}, {"", "/", ""}, {"", "/projects/p", ""}, {"", "/root", ""}, {"", "../etc", ""},
	} {
		if got, err := ownPath(c.project, c.file); (err == nil) != (c.want != "") || err == nil && got != c.want {
			t.Errorf("%q %q: %q %v", c.project, c.file, got, err)
		}
	}
}
