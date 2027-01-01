package tabs

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// join connects both ends as the app does, and returns the socket.
func join(t *testing.T, answer func(context.Context, Request) Answer) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip(err)
	}
	asked, ask := io.Pipe()
	answers, give := io.Pipe()
	go Serve(l, answers, ask)
	go Relay(t.Context(), asked, give, answer)
	t.Cleanup(func() { give.Close(); ask.Close() })
	return socket
}

func TestAsk(t *testing.T) {
	long := strings.Repeat("ä\n", 1<<20)
	socket := join(t, func(_ context.Context, r Request) Answer {
		if r.Do == Text {
			return Answer{Text: long}
		}
		return Answer{Tabs: []Tab{{ID: 4, URL: r.Address}}, Error: "no such site"}
	})
	if a, err := Ask(t.Context(), socket, Request{Do: Text}); err != nil || a.Text != long {
		t.Errorf("%d bytes, %v", len(a.Text), err)
	}
	a, err := Ask(t.Context(), socket, Request{Do: Open, Address: "http://example.com"})
	if err == nil || err.Error() != "no such site" || len(a.Tabs) != 1 || a.Tabs[0].URL != "http://example.com" {
		t.Errorf("%+v %v", a, err)
	}
	if _, err := Ask(t.Context(), socket, Request{Do: Open, Address: strings.Repeat("<", maxRequest)}); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Error(err)
	}
	if _, err := Ask(t.Context(), socket+"x", Request{}); err == nil {
		t.Error("an answer without a socket")
	}
}

// TestOrder gives the answers in another order than that of the requests, and
// refuses more at once than allowed.
func TestOrder(t *testing.T) {
	slow := make(chan struct{})
	started := make(chan struct{})
	socket := join(t, func(_ context.Context, r Request) Answer {
		started <- struct{}{}
		if r.Do == "wait" {
			<-slow
		}
		return Answer{Tabs: []Tab{{ID: r.ID}}}
	})
	var all sync.WaitGroup
	ask := func(do string, id int) {
		if a, err := Ask(t.Context(), socket, Request{Do: do, ID: id}); err != nil || a.Tabs[0].ID != id {
			t.Errorf("%d: %+v %v", id, a, err)
		}
	}
	for id := 1; id < maxAtOnce; id++ {
		all.Go(func() { ask("wait", id) })
		<-started
	}
	go func() { <-started }()
	ask("now", maxAtOnce) // is answered before the others
	all.Go(func() { ask("wait", maxAtOnce+1) })
	<-started
	if _, err := Ask(t.Context(), socket, Request{}); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Error(err)
	}
	close(slow)
	all.Wait()
}

func TestRelayRefuses(t *testing.T) {
	never := func(context.Context, Request) Answer { t.Error("asked"); return Answer{} }
	for _, in := range []string{"no JSON\n", strings.Repeat("x", 2*maxRequest)} {
		if Relay(t.Context(), strings.NewReader(in), io.Discard, never) == nil {
			t.Errorf("%.10q: no error", in)
		}
	}
}
