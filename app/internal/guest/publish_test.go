package guest

import (
	"io"
	"slices"
	"testing"
)

func TestLines(t *testing.T) {
	var got []string
	l := &lines{each: func(s string) { got = append(got, s) }}
	for _, s := range []string{"one\ntw", "o\n", "\nrest"} {
		io.WriteString(l, s)
	}
	if want := []string{"one", "two", ""}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestNotPublished(t *testing.T) {
	for line, want := range map[string]string{
		"gvx: warning: could not auto-publish 0.0.0.0:4000/tcp: listen tcp4 0.0.0.0:4000: bind: address already in use": "4000",
		"gvx: warning: could not auto-publish 0.0.0.0:53/udp: listen udp4 0.0.0.0:53: bind: address already in use":     "",
		"gvx: warning: could not auto-publish 0.0.0.0:80/tcp: listen tcp4 0.0.0.0:80: bind: permission denied":          "",
		"gvx: auto-published 0.0.0.0:4000 -> 4000/tcp":                                                                  "",
	} {
		got := ""
		if m := notPublished.FindStringSubmatch(line); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%s: port %q, want %q", line, got, want)
		}
	}
}

func TestListens(t *testing.T) {
	const state = `  sl  local_address rem_address   st tx_queue
   0: 0100007F:0FA0 00000000:0000 0A 00000000:00000000
   1: 0100007F:1770 0100007F:0FA1 01 00000000:00000000
-A DOCKER ! -i docker0 -p tcp -m tcp --dport 8080 -j DNAT --to-destination 172.17.0.2:80
`
	for port, want := range map[int]bool{4000: true, 6000: false, 4001: false, 8080: true, 80: false, 808: false} {
		if got := listens(state, port); got != want {
			t.Errorf("port %d: %v", port, got)
		}
	}
}

func TestHelperGone(t *testing.T) {
	g := New(Config{Tool: t.TempDir() + "/gone"}, Net{})
	cmd := g.helper(t.Context(), "exec")
	if err := cmd.Run(); err == nil || cmd.Process != nil {
		t.Errorf("%v, process %v", err, cmd.Process)
	}
}

func TestStartedSince(t *testing.T) {
	g := New(Config{}, Net{})
	open, local := Settings{Network: "open"}, Settings{Network: "local"}
	before := g.boot(nil)
	g.proc = &Process{}
	g.boot(&open)
	if !g.startedSince(before, open) {
		t.Error("would start again after a start that was under way")
	}
	if g.startedSince(before, local) {
		t.Error("ignores other settings")
	}
	if g.startedSince(g.boot(nil), open) {
		t.Error("ignores a restart that the user asks for later")
	}
	g.proc = nil
	if g.startedSince(before, open) {
		t.Error("does not start a guest that has ended")
	}
}
