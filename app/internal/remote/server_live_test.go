package remote

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/macshell"
)

// TestLiveServer uses the server on a Linux machine. GO_WORKSPACE_LINK is what
// `go-workspace link create --terminal` printed there. It makes a workspace of
// its own and deletes it.
func TestLiveServer(t *testing.T) {
	link := os.Getenv("GO_WORKSPACE_LINK")
	if link == "" {
		t.Skip("set GO_WORKSPACE_LINK to a link of a server")
	}
	r, heard := testRemotes(t)
	if _, err := r.Add(link, "server"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, heard, "connected", inState("connected"))
	call := func(service, method string, args ...any) string {
		t.Helper()
		raw := []json.RawMessage{}
		for _, a := range args {
			b, _ := json.Marshal(a)
			raw = append(raw, b)
		}
		out, err := r.Call(t.Context(), "server", service, method, raw)
		if err != nil {
			t.Fatal(method, err)
		}
		return string(out)
	}
	var made struct{ ID string }
	if err := json.Unmarshal([]byte(call("Workspaces", "Create", "link test")), &made); err != nil || made.ID == "" {
		t.Fatal(made, err)
	}
	defer call("Workspaces", "Delete", made.ID)
	defer call("Workspaces", "Stop", made.ID)
	call("Workspaces", "Start", made.ID, guest.Settings{Network: "open"})
	term := func(place, typed string) string {
		t.Helper()
		c := &testConn{ctx: t.Context(), in: make(chan []byte, 3)}
		c.in <- append([]byte{guest.FrameOpen}, place...)
		c.in <- []byte{guest.FrameResize, 0, 100, 0, 30}
		c.in <- append([]byte{guest.FrameInput}, typed...)
		if err := r.Terminal(c); err != nil {
			t.Fatal(err)
		}
		return string(c.out)
	}
	if out := term("server:"+made.ID+"/", "echo it-is-$(uname -n) $(stty size); echo kept > /projects/note; exit\n"); !strings.Contains(out, "it-is-"+made.ID+".sandbox 30 100") {
		t.Errorf("terminal: %q", out)
	}
	if out := term("server:"+macshell.Place+"/", "echo it-is-$(whoami)-$(test -d /run/systemd && echo outside); exit\n"); !strings.Contains(out, "-outside") {
		t.Errorf("terminal of the server itself: %q", out)
	}
	// A snapshot brings back what was there.
	var shot struct{ ID string }
	if err := json.Unmarshal([]byte(call("Workspaces", "TakeSnapshot", made.ID, "one")), &shot); err != nil || shot.ID == "" {
		t.Fatal(shot, err)
	}
	term("server:"+made.ID+"/", "echo changed > /projects/note; exit\n")
	t.Log("space: ", call("Workspaces", "SnapshotSpace"))
	call("Workspaces", "RestoreSnapshot", made.ID, shot.ID)
	if out := term("server:"+made.ID+"/", "cat /projects/note; exit\n"); !strings.Contains(out, "kept") {
		t.Errorf("after the snapshot: %q", out)
	}
	if a := call("Workspaces", "AddOns", made.ID); !strings.Contains(a, "docker") {
		t.Error(a)
	}
}
