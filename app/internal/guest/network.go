package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"go-workspace/internal/netwatch"
	"go-workspace/internal/routing"
)

// Net is how a workspace uses its networks. Changes apply at once.
type Net struct {
	netwatch.Config              // programs and hosts, names, DNS servers
	Plan            routing.Plan `json:"plan"` // which way addresses go
	IPhone          PhoneChoice  `json:"iphone"`
}

func (n Net) Checked() (Net, error) {
	var err error
	if n.Config, err = n.Config.Normalize(); err != nil {
		return n, err
	}
	if n.IPhone, err = n.IPhone.normalize(); err != nil {
		return n, err
	}
	n.Config.Phone = netwatch.Phone{} // the app decides it, by what is plugged in
	_, err = n.Plan.Routes()
	return n, err
}

// paths is the part of it for `wifi connect` and `wifi phone`. With the phone
// switched off, nothing leads to it.
func (n Net) paths() string {
	plan := n.Plan
	if !n.IPhone.On {
		plan.Phone = ""
		if plan.Rest == routing.Phone {
			plan.Rest = ""
		}
	}
	b, _ := json.Marshal(struct {
		routing.Plan
		DNS []string `json:"dns"`
	}{plan, n.DNS})
	return string(b)
}

// localSubnets lists the private subnets that go through the Mac, for guests
// that may reach no others there. Public addresses need no permission.
func (n Net) localSubnets() (string, error) {
	l, err := routing.Parse(n.Plan.Mac)
	if err != nil {
		return "", err
	}
	var out []string
	for _, p := range l.Include {
		if p.Addr().IsPrivate() {
			out = append(out, p.String())
		}
	}
	if len(out) == 0 {
		return "", errors.New("list at least one local subnet for this Mac, such as 192.168.1.0/24")
	}
	return strings.Join(out, ","), nil
}

// Interfaces is what the guest says about its network. It passes on the
// output of ip(8).
type Interfaces struct {
	Links  json.RawMessage `json:"links"`
	Routes json.RawMessage `json:"routes"`
	DNS    []string        `json:"dns"`
}

func (g *Guest) Interfaces(ctx context.Context) (Interfaces, error) {
	const script = `ip -j -s addr show && echo && ip -j route show && echo && cat /etc/resolv.conf`
	out, err := g.Output(ctx, "sh", "-c", script)
	if err != nil {
		return Interfaces{}, err
	}
	links, rest, _ := bytes.Cut(out, []byte("\n\n"))
	routes, resolv, _ := bytes.Cut(rest, []byte("\n\n"))
	if !json.Valid(links) || !json.Valid(routes) {
		return Interfaces{}, errors.New("the guest gave no usable answer about its network")
	}
	i := Interfaces{Links: links, Routes: routes, DNS: []string{}}
	for line := range strings.Lines(string(resolv)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			i.DNS = append(i.DNS, f[1])
		}
	}
	return i, nil
}

// Address is one answer of Resolve, and the interface that leads there.
type Address struct {
	Address   string `json:"address"`
	Interface string `json:"interface"`
}

func (g *Guest) Resolve(ctx context.Context, name string) ([]Address, error) {
	name = strings.TrimSpace(name)
	if c, err := (netwatch.Config{Names: []netwatch.Name{{Name: name, Address: "192.0.2.1"}}}).Normalize(); err != nil {
		return nil, err
	} else {
		name = c.Names[0].Name
	}
	const script = `for a in $(getent ahostsv4 "$1" | awk '{print $1}' | sort -u); do
	echo "$a $(ip -j route get "$a" | jq -r '.[0].dev')"; done`
	out, err := g.Output(ctx, "sh", "-c", script, "sh", name)
	if err != nil {
		return nil, err
	}
	var found []Address
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if a, err := netip.ParseAddr(f[0]); err == nil {
			dev := ""
			if len(f) > 1 && f[1] != "null" {
				dev = f[1]
			}
			found = append(found, Address{a.String(), dev})
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no IPv4 address found for %s", name)
	}
	return found, nil
}

// Output runs a short command.
func (g *Guest) Output(ctx context.Context, argv ...string) ([]byte, error) {
	p := g.Current()
	if p == nil {
		return nil, errors.New("the workspace is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	cmd := g.Command(ctx, p, argv...)
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(Explain(stderr.String()))
	}
	return out, nil
}
