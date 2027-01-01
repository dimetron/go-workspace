package inguest

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"go-workspace/internal/tabs"
)

func TestBrowse(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip(err)
	}
	asked, ask := io.Pipe()
	answers, give := io.Pipe()
	defer give.Close()
	defer ask.Close()
	got := make(chan tabs.Request, 1)
	go tabs.Serve(l, answers, ask)
	go tabs.Relay(t.Context(), asked, give, func(_ context.Context, r tabs.Request) tabs.Answer {
		got <- r
		switch r.Do {
		case tabs.Text:
			return tabs.Answer{Text: "one\n\x1b]52;c;eA==\x07two", Cut: true}
		case tabs.Close:
			return tabs.Answer{Error: "no such tab"}
		}
		return tabs.Answer{Tabs: []tabs.Tab{{ID: 3, URL: "http://localhost:3000/", Title: "A\n4\tB\x1b[2J"}}}
	})
	const line = "3\thttp://localhost:3000/\tA 4 B[2J\n"
	for _, c := range []struct {
		args     string
		want     tabs.Request // nothing if it must not ask
		code     int
		out, err string
	}{
		{"open localhost:3000", tabs.Request{Do: "open", Address: "localhost:3000", Project: "shop"}, 0, line, ""},
		{"go 3 example.com", tabs.Request{Do: "go", ID: 3, Address: "example.com", Project: "shop"}, 0, line, ""},
		{"list", tabs.Request{Do: "list", Project: "shop"}, 0, line, ""},
		{"text 3", tabs.Request{Do: "text", ID: 3, Project: "shop"}, 0, "one\n]52;c;eA==two\n", "only its start"},
		{"close 9", tabs.Request{Do: "close", ID: 9, Project: "shop"}, 1, "", "no such tab"},
		{"text x", tabs.Request{}, 2, "", "is a number"},
		{"open", tabs.Request{}, 2, "", "use: browser open ADDRESS"},
		{"dance", tabs.Request{}, 2, "", "no command"},
	} {
		var out, problems strings.Builder
		code := browse(t.Context(), socket, "/projects/shop/web", strings.Fields(c.args), &out, &problems)
		var r tabs.Request
		select {
		case r = <-got:
		default:
		}
		if code != c.code || r != c.want || out.String() != c.out || !strings.Contains(problems.String(), c.err) {
			t.Errorf("%s: code %d, asked %+v, out %q, err %q", c.args, code, r, out.String(), problems.String())
		}
	}
}
