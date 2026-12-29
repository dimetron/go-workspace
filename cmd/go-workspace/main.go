// go-workspace boots a local Linux guest with gvx and connects a USB WiFi adapter
// to it.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"z.gfire.dev/gvx/pkg/gvx"
	"z.gfire.dev/gvx/pkg/netbackend"
	"z.gfire.dev/gvx/pkg/rungvx"

	"go-workspace/internal/natwatch"
	"go-workspace/internal/profile"
	"go-workspace/internal/usb"
	"go-workspace/internal/usbproxy"
	"go-workspace/internal/wificli"
)

const usage = `go-workspace boots a local Linux guest (gvx) with a USB WiFi adapter attached.

  go-workspace scan [flags]        list nearby networks, from inside the guest
  go-workspace info                show the adapter, from inside the guest
  go-workspace shell [flags]       open a shell in the guest (flags as for run)
  go-workspace host COMMAND        run a radio command on macOS without a guest
  go-workspace run [flags] IMAGE   run any image with the adapter attached
                              (rungvx syntax, plus the two flags below)

  --usb VENDOR:PRODUCT[@LOCATION] | none
        the USB device to attach
  --local-subnet CIDR[,CIDR...]
        private subnets the guest may reach through this Mac's own network;
        naming any closes all the others, and the Mac itself

  go-workspace workspace COMMAND   list, create, start, stop, remove, exec, shell
  go-workspace project COMMAND     list, add, open, sync, remove
        control the running app; add help for details

Every other command is passed to rungvx (exec, ps, images, volume, ...).
GO_WORKSPACE_LINUX overrides the folder that holds the guest image.
`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return 0
	}
	switch args[0] {
	case "workspace", "ws", "sandbox", "project", "disk", "link", "proxy":
		return appCommand(args)
	case "host":
		return host(args[1:])
	case "attach":
		return attach(args[1:])
	case "shell":
		return guest(append([]string{"-it"}, args[1:]...), "/bin/sh", "-l")
	case "scan", "info":
		// The radio commands need no network, so give the guest none.
		return guest([]string{"--net=none"}, append([]string{"wifi"}, args...)...)
	}
	if args[0] == "run" {
		limitGarbage()
		if err := profile.OfferOnSocket(); err != nil {
			fmt.Fprintln(os.Stderr, "go-workspace: no profiles:", err)
		}
	}
	return rungvx.MainWithPlugins(args, &plugin{})
}

// garbagePercent is how much the heap of a guest's kernel may grow, relative to
// what is in use, before Go collects it. gvx keeps the files of all running
// programs in that heap, 2.7 GB for a cluster, and Go's default of 100 lets it
// take as much again. Collecting is cheap: most of the heap has no pointers.
const garbagePercent = 25

// limitGarbage sets garbagePercent unless the user chose with GOGC.
func limitGarbage() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(garbagePercent)
	}
}

// host runs a radio command in this process, for driver development.
func host(args []string) int {
	dir, err := linuxDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "go-workspace:", err)
		return 1
	}
	return wificli.Main(wificli.DefaultID, filepath.Join(dir, "src", "rtw8822b_fw.bin"), args, os.Stdout, os.Stderr)
}

// guest runs argv in the bundled image.
func guest(flags []string, argv ...string) int {
	dir, err := linuxDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "go-workspace:", err)
		return 1
	}
	args := append([]string{"run", "--cache-dir", filepath.Join(dir, "cache"), "--pull=never"}, flags...)
	args = append(args, filepath.Join(dir, "image.tar"))
	return rungvx.MainWithPlugins(append(args, argv...), &plugin{})
}

// linuxDir finds the folder with the guest image: next to the executable or
// in the working directory.
func linuxDir() (string, error) {
	if d := os.Getenv("GO_WORKSPACE_LINUX"); d != "" {
		return filepath.Abs(d)
	}
	var tried []string
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		tried = append(tried, filepath.Dir(exe), filepath.Join(filepath.Dir(exe), "linux"))
	}
	if wd, err := os.Getwd(); err == nil {
		tried = append(tried, filepath.Join(wd, "linux"))
	}
	for _, d := range tried {
		if _, err := os.Stat(filepath.Join(d, "image.tar")); !errors.Is(err, fs.ErrNotExist) {
			return d, err
		}
	}
	return "", fmt.Errorf("no image.tar in %s; build it with `task image`", strings.Join(tried, ", "))
}

// plugin adds the go-workspace flags to rungvx run.
type plugin struct {
	device string
	local  []netip.Prefix
	watch  bool
}

func (p *plugin) Name() string         { return "usb" }
func (p *plugin) BuildSummary() string { return "usbfs-proxy" }

func (p *plugin) RegisterFlags(fs *flag.FlagSet) {
	fs.StringVar(&p.device, "usb", fmt.Sprintf("%04x:%04x", wificli.DefaultID.Vendor, wificli.DefaultID.Product),
		"USB device to attach as VENDOR:PRODUCT[@LOCATION] in hex, or none")
	fs.Func("local-subnet", "Private subnet that the guest may reach through the host's network, as CIDR or a single address; repeat or separate with commas. Closes every other private subnet and the host itself", func(v string) error {
		subnets, err := parseSubnets(v)
		p.local = append(p.local, subnets...)
		return err
	})
	fs.BoolVar(&p.watch, "watch-network", false, "Apply the network configurations that arrive on "+watchFilesAre+", one JSON object a line, and report connections on the second one")
}

func (p *plugin) ApplyConfig(cfg *gvx.Config) error {
	if p.watch {
		configs, reports, err := watchFiles()
		if err != nil {
			return err
		}
		if err := natwatch.Attach(cfg, configs, reports, profile.ClosedPort()); err != nil {
			return err
		}
	}
	if len(p.local) > 0 {
		if cfg.NetworkMode != gvx.NetModeNAT {
			return errors.New("--local-subnet needs the default --net=nat")
		}
		cfg.IsolateLAN = true
		cfg.IsolateLANAllow = p.local
	}
	if p.device == "none" {
		return nil
	}
	id, err := parseID(p.device)
	if err != nil {
		return err
	}
	cfg.Extensions = append(cfg.Extensions, &usbproxy.Extension{ID: id})
	return nil
}

// parseSubnets reads comma-separated subnets. It uses gvx's own rules, so a
// mistake is reported as a flag error before anything starts.
func parseSubnets(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		p, err := netip.ParsePrefix(f)
		if a, addrErr := netip.ParseAddr(f); addrErr == nil {
			p, err = netip.PrefixFrom(a, a.BitLen()), nil
		}
		if err != nil {
			return nil, fmt.Errorf("%q is not a subnet such as 192.168.1.0/24", f)
		}
		out = append(out, p)
	}
	return out, netbackend.ValidateIsolateLANAllow(out)
}

func parseID(s string) (usb.ID, error) {
	dev, loc, hasLoc := strings.Cut(s, "@")
	v, p, ok := strings.Cut(dev, ":")
	hex := func(s string, bits int) uint64 {
		n, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, bits)
		ok = ok && err == nil
		return n
	}
	id := usb.ID{Vendor: uint16(hex(v, 16)), Product: uint16(hex(p, 16))}
	if hasLoc {
		id.Location = uint32(hex(loc, 32))
	}
	if !ok {
		return usb.ID{}, fmt.Errorf("--usb %q: want VENDOR:PRODUCT[@LOCATION], for example 2357:012d@08320000", s)
	}
	return id, nil
}
