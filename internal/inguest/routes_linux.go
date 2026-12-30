package inguest

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"go-workspace/internal/routing"
)

// hostNetwork spreads the guest's traffic over the Mac's network and the phone,
// and moves everything back at the end.
type hostNetwork struct {
	plan      routing.Plan
	moved     bool              // the default routes and the resolver are replaced
	phoneUp   bool              // phone0 has its address
	routes    []string          // the default routes that takeOver removed
	resolv    []byte            // the resolver configuration of before
	installed map[string]string // destination to the rest of the route
}

const (
	resolvConf = "/etc/resolv.conf"
	macLink    = "eth0"
	macGateway = "10.0.2.2"
	macSubnet  = "10.0.2.0/24"
)

func ip(args string) (string, error) {
	out, err := exec.Command("ip", strings.Fields(args)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("ip %s: %s", args, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// takeOver replaces the default routes, which the guest got at the start, with
// those of the plan. It remembers them for restore.
func (h *hostNetwork) takeOver() {
	if h.moved {
		return
	}
	h.moved = true
	h.resolv, _ = os.ReadFile(resolvConf)
	out, _ := ip("route show default")
	for line := range strings.Lines(out) {
		h.routes = append(h.routes, strings.TrimSpace(line))
		ip("route del " + strings.TrimSpace(line))
	}
	if len(h.routes) > 0 { // there is a Mac network to fall back on
		ip("route add " + macSubnet + " dev " + macLink)
	}
}

// startPhone gives phone0 its address, once.
func (h *hostNetwork) startPhone() error {
	if h.phoneUp {
		return nil
	}
	if _, err := ip("addr replace " + routing.PhoneGuest + "/24 dev " + routing.PhoneLink); err != nil {
		return err
	}
	if _, err := ip("link set " + routing.PhoneLink + " up"); err != nil {
		return err
	}
	h.phoneUp = true
	return nil
}

// wanted returns the routes for the plan: a destination and the rest.
func (h *hostNetwork) wanted(plan []routing.Route) map[string]string {
	out := map[string]string{}
	for _, r := range plan {
		way := "via " + macGateway + " dev " + macLink
		if r.Way == routing.Phone {
			way = "via " + routing.PhoneGateway + " dev " + routing.PhoneLink
		} else if h.moved && len(h.routes) == 0 {
			continue // the Mac's network is switched off
		}
		to := r.Prefix.String()
		if r.Prefix.Bits() == 0 {
			if !h.moved {
				continue // the default route is the Mac's already
			}
			to = "default"
		}
		out[to] = way
	}
	return out
}

// route brings the routes and the resolver in line with the plan.
func (h *hostNetwork) route() (problem string) {
	var problems []string
	plan, err := h.plan.Routes()
	if err != nil {
		return err.Error()
	}
	toPhone := func(r routing.Route) bool { return r.Way == routing.Phone }
	if slices.ContainsFunc(plan, toPhone) {
		if err := h.startPhone(); err != nil {
			problems = append(problems, err.Error())
		}
	}
	// Taking the defaults over is not needed while the Mac's stay the ones to use.
	if slices.ContainsFunc(plan, func(r routing.Route) bool { return r.Prefix.Bits() == 0 && toPhone(r) }) {
		h.takeOver()
	}
	want := h.wanted(plan)
	for to, way := range h.installed {
		if want[to] != way {
			ip("route del " + to + " " + way)
			delete(h.installed, to)
		}
	}
	if h.installed == nil {
		h.installed = map[string]string{}
	}
	for to, way := range want {
		if h.installed[to] == way {
			continue
		}
		if _, err := ip("route add " + to + " " + way); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		h.installed[to] = way
	}

	resolv := h.resolv
	if strings.Contains(want["default"], routing.PhoneLink) {
		// The Mac asks the phone's servers, or the chosen ones, over the phone.
		resolv = []byte("nameserver " + routing.PhoneGateway + "\n")
	} // else names are the business of the Mac's network, like all the rest
	if resolv != nil {
		if err := os.WriteFile(resolvConf, resolv, 0o644); err != nil {
			problems = append(problems, err.Error())
		}
	}
	slices.Sort(problems)
	return strings.Join(problems, "; ")
}

func (h *hostNetwork) restore() {
	for to, way := range h.installed {
		ip("route del " + to + " " + way)
	}
	h.installed = nil
	if !h.moved {
		return
	}
	h.moved = false
	if len(h.routes) > 0 {
		for _, r := range h.routes {
			ip("route add " + r)
		}
		ip("route del " + macSubnet + " dev " + macLink) // covered by the default route again
	}
	if h.resolv != nil {
		os.WriteFile(resolvConf, h.resolv, 0o644)
	}
}
