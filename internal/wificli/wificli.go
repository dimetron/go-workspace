// Package wificli holds the radio commands. The same code is the guest's
// /usr/local/bin/wifi and the host's `go-workspace host`.
package wificli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"go-workspace/internal/addons"
	"go-workspace/internal/dot11"
	"go-workspace/internal/rtl8822b"
	"go-workspace/internal/usb"
)

// DefaultID is the TP-Link Archer T3U (RTL8822BU).
var DefaultID = usb.ID{Vendor: 0x2357, Product: 0x012d}

// FirmwarePath is where Linux keeps the adapter's firmware.
const FirmwarePath = "/lib/firmware/rtw88/rtw8822b_fw.bin"

const usage = `usage: wifi COMMAND [flags]

  info    show the adapter
  scan    list nearby networks (listens only, never transmits)
  connect NAME
          join a network and route traffic through it until Ctrl-C;
          asks for the password, or reads it from standard input
  proxy SOCKET
          serve a SOCKS5 proxy on a Unix socket, for the app's browser
  addons VERSION
          print the state of Docker, k3s, the registry of this version and
          Tailscale as JSON, for the command addon
  phone   route addresses through phone0, the link to the phone, until the
          input ends; reads one JSON plan on each line, as connect -plan does
`

// Main runs one command and returns the exit code.
func Main(id usb.ID, firmware string, args []string, stdout, stderr io.Writer) int {
	if handled := leaseEvent(args, stdout); handled {
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "info":
		err = info(id, firmware, args[1:], stdout, stderr)
	case "scan":
		err = scan(ctx, id, firmware, args[1:], stdout, stderr)
	case "connect":
		err = connect(ctx, id, firmware, args[1:], stdout, stderr)
	case "proxy":
		err = proxy(ctx, args[1:], stdout)
	case "agent":
		err = agent(ctx, args[1:])
	case "addons":
		if len(args) != 2 {
			err = errors.New("usage: wifi addons VERSION")
			break
		}
		err = json.NewEncoder(stdout).Encode(addons.Guest(args[1]).Read(ctx))
	case "phone":
		err = phoneRoutes(ctx, args[1:], os.Stdin, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "wifi: unknown command %q\n%s", args[0], usage)
		return 2
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	}
	fmt.Fprintln(stderr, "wifi:", err)
	return 1
}

// errUsage is a flag error that the flag package has already printed.
var errUsage = errors.New("usage")

func parse(fs *flag.FlagSet, args []string, stderr io.Writer) error {
	return parseArgs(fs, args, stderr, 0)
}

// parseArgs parses flags that are followed by exactly n arguments.
func parseArgs(fs *flag.FlagSet, args []string, stderr io.Writer, n int) error {
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	if fs.NArg() > n {
		fmt.Fprintf(stderr, "wifi: unexpected argument %q\n", fs.Arg(n))
		return errUsage
	}
	if fs.NArg() < n {
		fmt.Fprintf(stderr, "wifi %s: an argument is missing\n", fs.Name())
		return errUsage
	}
	return nil
}

// withRadio starts the radio, runs f, and powers the radio off again.
func withRadio(id usb.ID, firmware string, f func(*rtl8822b.Chip) error) (err error) {
	fw, err := os.ReadFile(firmware)
	if err != nil {
		return fmt.Errorf("firmware: %w", err)
	}
	dev, err := usb.Open(id)
	if err != nil {
		return err
	}
	defer dev.Close()
	chip, err := rtl8822b.Start(dev, fw)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, chip.Close()) }()
	return f(chip)
}

func info(id usb.ID, firmware string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parse(fs, args, stderr); err != nil {
		return err
	}
	return withRadio(id, firmware, func(c *rtl8822b.Chip) error {
		i := c.Info()
		if *asJSON {
			return json.NewEncoder(stdout).Encode(i)
		}
		fmt.Fprintf(stdout, "chip      %s cut %s, %dx%d, RF front end %d\nMAC       %s\nfirmware  %s\n",
			i.Chip, i.Cut, i.Antennas, i.Antennas, i.FrontEnd, i.Address, i.Firmware)
		return nil
	})
}

func scan(ctx context.Context, id usb.ID, firmware string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print one JSON array")
	dwell := fs.Duration("dwell", 220*time.Millisecond, "time on each channel; beacons usually come every 102ms")
	list := fs.String("channels", "all", "all, 2, 5, or a list such as 1,6,36")
	if err := parse(fs, args, stderr); err != nil {
		return err
	}
	channels, err := parseChannels(*list)
	if err != nil {
		return err
	}
	return withRadio(id, firmware, func(c *rtl8822b.Chip) error {
		found, frames, err := survey(ctx, c, channels, *dwell)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(stdout).Encode(found)
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "BSSID\tSIGNAL\tCH\tWIDTH\tSTD\tSECURITY\tSSID")
		for _, b := range found {
			name := b.SSID
			if name == "" {
				name = "(hidden)"
			}
			fmt.Fprintf(tw, "%s\t%d dBm\t%d\t%d\t%s\t%s\t%s\n", b.BSSID, b.Signal, b.Channel, b.Width, b.Standard, b.Security, name)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "%d networks, %d frames on %d channels\n", len(found), frames, len(channels))
		return nil
	})
}

// survey listens on each channel and returns the networks, strongest first.
func survey(ctx context.Context, c *rtl8822b.Chip, channels []int, dwell time.Duration) ([]dot11.BSS, int, error) {
	if err := c.SetChannel(channels[0]); err != nil {
		return nil, 0, err
	}
	rx, stop := context.WithCancel(ctx)
	defer stop()
	seen := map[string]*dot11.BSS{}
	frames := 0
	done := make(chan error, 1)
	go func() {
		done <- c.Receive(rx, func(f rtl8822b.Frame) {
			frames++
			b, ok := dot11.ParseBeacon(f.Data, f.Channel)
			if !ok {
				return
			}
			if n, ok := dot11.ParseNetwork(f.Data, f.Channel); ok {
				if err := n.Joinable(); err != nil {
					b.Problem = err.Error()
				}
			}
			old := seen[b.BSSID]
			if old == nil {
				old = &dot11.BSS{Signal: -128}
				seen[b.BSSID] = old
			}
			b.Beacons = old.Beacons + 1
			if b.Signal = old.Signal; f.Signal != 0 { // 0 means not measured
				b.Signal = max(old.Signal, f.Signal)
			}
			if b.SSID == "" {
				b.SSID = old.SSID
			}
			*old = b
		})
	}()

	var err error
	for i, ch := range channels {
		if i > 0 {
			if err = c.SetChannel(ch); err != nil {
				break
			}
		}
		select {
		case err = <-done:
			// The receiver ends early only on failure or cancellation.
			return nil, frames, errors.Join(err, ctx.Err())
		case <-time.After(dwell):
		}
	}
	stop()
	if err = errors.Join(err, <-done, ctx.Err()); err != nil {
		return nil, frames, err
	}
	out := make([]dot11.BSS, 0, len(seen))
	for _, b := range seen {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b dot11.BSS) int {
		if a.Signal != b.Signal {
			return b.Signal - a.Signal
		}
		return strings.Compare(a.BSSID, b.BSSID)
	})
	return out, frames, nil
}

func parseChannels(s string) ([]int, error) {
	all := rtl8822b.Channels()
	switch s {
	case "all":
		return all, nil
	case "2":
		return slices.DeleteFunc(all, func(c int) bool { return c > 14 }), nil
	case "5":
		return slices.DeleteFunc(all, func(c int) bool { return c <= 14 }), nil
	}
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || !slices.Contains(all, n) {
			return nil, fmt.Errorf("unsupported channel %q", f)
		}
		out = append(out, n)
	}
	return out, nil
}
