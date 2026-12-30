package netwatch

import (
	"net/netip"
	"strings"
	"testing"
)

func TestCommandLine(t *testing.T) {
	for want, args := range map[string][]string{
		"curl -sS https://example.com/a?b=c":            {"curl", "-sS", "https://example.com/a?b=c"},
		"git commit --author=Sam -m 'two words'":        {"git", "commit", "--author=Sam", "-m", "two words"},
		"node 'it'\\''s' ''":                            {"node", "it's", ""},
		"x --token [hidden] next":                       {"x", "--token", "s3cret", "next"},
		"x --api-key=[hidden] DB_PASSWORD=[hidden]":     {"x", "--api-key=s3cret", "DB_PASSWORD=s3cret"},
		"/usr/bin/curl -u [hidden] https://example.com": {"/usr/bin/curl", "-u", "sam:s3cret", "https://example.com"},
		"curl --user=[hidden] -u[hidden]":               {"curl", "--user=sam:s3cret", "-usam:s3cret"},
		"curl -H 'Authorization: [hidden]'":             {"curl", "-H", "Authorization: Bearer s3cret"},
		"curl -H 'X-Api-Key: [hidden]'":                 {"curl", "-H", "X-Api-Key: s3cret"},
		"git clone https://[hidden]@example.com/x":      {"git", "clone", "https://s3cret@example.com/x"},
		"tailscale up [hidden]":                         {"tailscale", "up", "tskey-auth-s3crets3cret"},
		"sh -c 'curl -u [hidden] https://example.com'":  {"sh", "-c", "curl -u sam:s3cret https://example.com"},
	} {
		if got := CommandLine(args); got != want {
			t.Errorf("%q\n got %s\nwant %s", args, got, want)
		}
	}
	if got := CommandLine([]string{"curl", "https://example.com/?access_token=s3cret&page=2"}); got != "curl https://example.com/?access_token=[hidden]&page=2" {
		t.Error(got)
	}
	if got := CommandLine([]string{"x\x1b[2J", "a\u202eb", "\xff"}); strings.ContainsAny(got, "\x1b\u202e") {
		t.Errorf("%q", got)
	}
	if got := CommandLine([]string{strings.Repeat("é", maxCommand)}); len(got) > maxCommand+3 || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("%d bytes", len(got))
	}
	if CommandLine(nil) != "" {
		t.Error("something from nothing")
	}
}

func TestContainerOf(t *testing.T) {
	id, other := strings.Repeat("0a", 32), strings.Repeat("1b", 32)
	for path, want := range map[string]string{
		"/docker/" + id: id, "/system.slice/docker-" + id + ".scope": id, "/kubepods/burstable/podx/" + id: id,
		"/docker/" + other + "/docker/" + id + "/init": id, "/": "", "/user/" + id + "ff": "", "": "",
	} {
		if got := ContainerOf(path); got != want {
			t.Errorf("%s: %q", path, got)
		}
	}
}

func TestProcessesOfRecords(t *testing.T) {
	w := New()
	to := netip.MustParseAddrPort("192.0.2.1:443")
	open := func(p *Process) { w.Open("", "", p, "tcp", to, nil).Close() }
	one, two, changed := NewProcess(Process{App: "/bin/x", PID: 1}), NewProcess(Process{App: "/bin/x", PID: 2}), NewProcess(Process{App: "/bin/x", PID: 3})
	open(one)
	open(two)
	open(changed)
	open(nil)
	if got := w.Take(); len(got) != 1 || got[0].App != "" || got[0].Processes != nil {
		t.Fatalf("only the unknown program needs no details: %+v", got)
	}
	one.Complete(Details{File: File{SHA256: "a"}})
	two.Complete(Details{File: File{SHA256: "a"}})
	got := w.Take()
	if len(got) != 1 || got[0].SHA256 != "a" || got[0].Allowed != 2 || len(got[0].Processes) != 2 {
		t.Fatalf("%+v", got)
	}
	changed.Complete(Details{File: File{SHA256: "b"}})
	if got = w.Take(); len(got) != 1 || got[0].SHA256 != "b" || got[0].Processes[0].PID != 3 {
		t.Fatalf("another file at the same path must be apart: %+v", got)
	}
	open(&Process{App: "/bin/x"})
	if got = w.Take(); len(got) != 1 || got[0].App != "/bin/x" || got[0].Processes != nil {
		t.Fatalf("one of several processes must not be named: %+v", got)
	}
	r := Record{}
	for i := range maxProcesses + 3 {
		r.Add(Record{Processes: []Process{{PID: int32(i)}}})
		r.Add(Record{Processes: []Process{{PID: int32(i)}}})
	}
	if len(r.Processes) != maxProcesses || r.Processes[0].PID != 3 {
		t.Errorf("%+v", r.Processes)
	}
}
