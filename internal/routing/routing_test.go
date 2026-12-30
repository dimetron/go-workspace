package routing

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func routes(t *testing.T, p Plan) string {
	t.Helper()
	r, err := p.Routes()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range r {
		out = append(out, fmt.Sprintf("%s %s", r.Prefix, r.Way))
	}
	return strings.Join(out, ", ")
}

const command = `sshuttle --disable-ipv6 -v \
-l 0.0.0.0 \
-r work    \
-x 127.0.0.1 -x 10.1.0.0/16 \
-x 172.17.0.0/12 # a comment
10.0.0.0/8 \
203.0.113.7, 203.0.113.7
10.1.2.3`

func TestRoutes(t *testing.T) {
	for _, c := range []struct {
		plan Plan
		want string
	}{
		{Plan{}, "0.0.0.0/0 mac"},
		{Plan{Rest: oldWiFi, Mac: "192.168.1.9/24"}, "0.0.0.0/0 mac, 192.168.1.0/24 mac"},
		{Plan{Phone: command}, "0.0.0.0/0 mac, 10.0.0.0/8 phone, 10.1.0.0/16 mac, 10.1.2.3/32 phone, 203.0.113.7/32 phone"},
		{Plan{Rest: Phone, Phone: command}, "0.0.0.0/0 phone, 10.0.0.0/8 phone, 10.1.0.0/16 mac, 10.1.2.3/32 phone, 172.16.0.0/12 mac, 203.0.113.7/32 phone"},
		{Plan{Rest: Phone, Mac: "10.0.0.0/8 -x 10.1.0.0/16"}, "0.0.0.0/0 phone, 10.0.0.0/8 mac, 10.1.0.0/16 phone"},
		{Plan{Mac: "0.0.0.0/0", Rest: Phone}, "0.0.0.0/0 mac"},
		{Plan{Mac: "10.0.0.0/8 -x10.0.0.0/8"}, "0.0.0.0/0 mac"},
		{Plan{Phone: "203.0.113.0/24"}, "0.0.0.0/0 mac, 203.0.113.0/24 phone"},
		{Plan{Rest: Phone}, "0.0.0.0/0 phone"},
		{Plan{Rest: Phone, Mac: "192.168.1.0/24"}, "0.0.0.0/0 phone, 192.168.1.0/24 mac"},
		{Plan{Phone: "0.0.0.0/0", Mac: "198.51.100.7"}, "0.0.0.0/0 phone, 198.51.100.7/32 mac"},
		{Plan{Phone: "203.0.113.0/24 -x 203.0.113.9"}, "0.0.0.0/0 mac, 203.0.113.0/24 phone, 203.0.113.9/32 mac"},
		{Plan{Phone: "10.0.3.0/24 203.0.113.5"}, "0.0.0.0/0 mac, 203.0.113.5/32 phone"}, // its own link is not for a list
	} {
		if got := routes(t, c.plan); got != c.want {
			t.Errorf("%+v:\n got %s\nwant %s", c.plan, got, c.want)
		}
	}
	for _, bad := range []Plan{{Mac: "example.com"}, {Mac: "10.0.0.0/8 -x"}, {Mac: "fe80::/10"}, {Rest: "vpn"}, {Mac: "10.0.0.0/8", Phone: "10.0.0.0/8"}, {Phone: "fe80::/10"}} {
		if _, err := bad.Routes(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(command)
	f.Fuzz(func(t *testing.T, s string) { Plan{Mac: s}.Routes() })
}

// TestOldPlan reads what an app with WiFi saved.
func TestOldPlan(t *testing.T) {
	var p Plan
	if err := json.Unmarshal([]byte(`{"rest":"wifi","mac":"192.168.1.0/24","wifi":"10.0.0.0/8","phone":""}`), &p); err != nil {
		t.Fatal(err)
	}
	if got, want := routes(t, p), "0.0.0.0/0 mac, 192.168.1.0/24 mac"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
