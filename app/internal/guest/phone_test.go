package guest

import (
	"encoding/json"
	"strings"
	"testing"

	"go-workspace/internal/netwatch"
	"go-workspace/internal/routing"
)

func TestPhoneChoice(t *testing.T) {
	for _, name := range []string{"", "en0", "en10", " en7 "} {
		if _, err := (PhoneChoice{On: true, Interface: name}).normalize(); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	// The name goes to a socket option and a command, so it is not free text.
	for _, name := range []string{"lo0", "utun3", "en", "en1000", "en1 -x", "en1/2", "../en1", "en1\x00"} {
		if _, err := (PhoneChoice{Interface: name}).normalize(); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestChosen(t *testing.T) {
	list := []MacInterface{
		{Name: "en1", Label: "Wi-Fi"},
		{Name: "en10", Label: "iPhone USB", Phone: true},
	}
	if i, ok := Chosen(PhoneChoice{On: true}, list); !ok || i.Name != "en10" {
		t.Errorf("the default is the iPhone: %+v %v", i, ok)
	}
	if i, ok := Chosen(PhoneChoice{On: true, Interface: "en1"}, list); !ok || i.Name != "en1" {
		t.Errorf("a named one: %+v %v", i, ok)
	}
	if _, ok := Chosen(PhoneChoice{On: true, Interface: "en98"}, list); ok {
		t.Error("an interface that is not there was found")
	}
	if _, ok := Chosen(PhoneChoice{On: true}, list[:1]); ok {
		t.Error("with no iPhone, the default found another interface")
	}
}

func TestNetPhone(t *testing.T) {
	n := Net{
		Config: netwatch.Config{Phone: netwatch.Phone{Interface: "en0", DNS: []string{"1.1.1.1"}}},
		IPhone: PhoneChoice{On: true},
		Plan:   routing.Plan{Phone: "198.51.100.0/24", Rest: routing.Phone},
	}
	got, err := n.Checked()
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Phone.Interface != "" || len(got.Config.Phone.DNS) != 0 {
		t.Errorf("a saved file chose the interface for the app: %+v", got.Config.Phone)
	}
	plan := func(n Net) routing.Plan {
		var p routing.Plan
		if err := json.Unmarshal([]byte(n.paths()), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(got); p.Phone != "198.51.100.0/24" || p.Rest != routing.Phone {
		t.Errorf("on: %+v", p)
	}
	got.IPhone.On = false
	if p := plan(got); p.Phone != "" || p.Rest == routing.Phone {
		t.Errorf("a switch that is off still leads to the phone: %+v", p)
	}
	if !strings.Contains(got.paths(), `"phone":""`) {
		t.Error("the plan has no phone field: ", got.paths())
	}

	bad := Net{IPhone: PhoneChoice{Interface: "wlan0"}}
	if _, err := bad.Checked(); err == nil {
		t.Error("a bad interface name was saved")
	}
}
