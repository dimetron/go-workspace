package guest

import (
	"fmt"
	"testing"
	"time"

	"go-workspace/internal/netwatch"
)

func TestHistory(t *testing.T) {
	g := New(Config{}, Net{})
	if h := g.History(); h == nil || len(h) != 0 {
		t.Errorf("empty history: %#v", h)
	}
	at := time.Date(2026, 1, 2, 3, 4, 10, 0, time.UTC)
	r := netwatch.Record{App: "/bin/x", Host: "example.com", Address: "192.0.2.1", Protocol: "tcp", Port: 443, Allowed: 1, Sent: 10, Last: at}
	later, denied, data := r, r, r
	later.Last, later.Address = at.Add(40*time.Second), ""
	denied.Host, denied.Allowed, denied.Denied, denied.Sent = "bad.test", 0, 1, 0
	data.Last, data.Allowed = at.Add(time.Minute), 0
	g.Traffic.add([]netwatch.Record{r, denied})
	g.Traffic.add([]netwatch.Record{later})
	g.Traffic.add([]netwatch.Record{data})
	h := g.History()
	if len(h) != 3 {
		t.Fatalf("%+v", h)
	}
	if h[0].Allowed != 2 || h[0].Sent != 20 || h[0].Address != "192.0.2.1" || h[0].Port != "tcp 443" || !h[0].Last.Equal(later.Last) {
		t.Errorf("one minute must be one entry: %+v", h[0])
	}
	if h[1].Host != "bad.test" || h[1].Denied != 1 || h[2].Allowed != 0 || h[2].Sent != 10 {
		t.Errorf("%+v", h[1:])
	}

	for i := range maxHistory + 5 {
		r.Host = fmt.Sprintf("h%d.test", i)
		g.Traffic.add([]netwatch.Record{r})
	}
	if h = g.History(); len(h) != maxHistory || h[len(h)-1].Host != r.Host || h[0].Host != "h5.test" {
		t.Errorf("%d entries, from %s to %s", len(h), h[0].Host, h[len(h)-1].Host)
	}
	g.ClearTraffic()
	if len(g.History()) != 0 || len(g.ListTraffic().Programs) != 0 {
		t.Error("clearing left something")
	}
}
