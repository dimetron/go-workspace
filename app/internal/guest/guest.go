package guest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go-workspace/app/internal/applog"
	"go-workspace/app/internal/keychain"
	"go-workspace/internal/profile"
)

const (
	bootTimeout  = 3 * time.Minute // the first start on a slow computer unpacks the image
	stopTimeout  = 5 * time.Second
	haltTimeout  = 8 * time.Second
	pauseTimeout = 15 * time.Second
	scanTimeout  = 90 * time.Second
	proxyTimeout = 10 * time.Second
)

// Settings are chosen before the guest boots. Changing them needs a restart.
type Settings struct {
	Adapter bool   `json:"adapter"` // attach the USB adapter
	Network string `json:"network"` // open, local (only subnets listed in Net), internet or none
	// OldSubnets moved to Net. It is only read.
	OldSubnets string `json:"subnets,omitempty"`
}

// Status is what the window shows about the guest.
type Status struct {
	State   string `json:"state"` // stopped, starting, running or paused
	Error   string `json:"error,omitempty"`
	Adapter bool   `json:"adapter"`
	// Missing says that the settings ask for the adapter, but it is not there.
	Missing bool `json:"missing,omitempty"`
}

// Config is what a guest needs to know. The functions may be nil.
type Config struct {
	ID                 string // of the workspace; names the guest
	Tool, Image, Cache string
	Folder             string // for sockets and files with a fixed name
	Home               string // for volumes and snapshots; if empty, Folder
	Passwords          keychain.Store
	Mac                *MacNet // the Mac's interfaces, shared by all guests

	Changed        func(Status)
	WiFiChanged    func(WiFi)
	TrafficChanged func()
	Shares         func() []Share                                                    // the folders of the Mac to mount
	Access         func(service string) bool                                         // whether the user allows it; nil allows all
	Need           func(ctx context.Context, sources []string, project string) error // shares what a container needs
}

// New returns a guest that is not running, with the networks of n.
func New(c Config, n Net) *Guest {
	if c.Changed == nil {
		c.Changed = func(Status) {}
	}
	if c.WiFiChanged == nil {
		c.WiFiChanged = func(WiFi) {}
	}
	if c.TrafficChanged == nil {
		c.TrafficChanged = func() {}
	}
	if c.Mac == nil {
		c.Mac = &MacNet{}
	}
	g := &Guest{Config: c, net: n, status: Status{State: "stopped"}, wifi: WiFi{State: "off"}, rerouted: func() {}}
	// The phone's part waits until the guest starts: it asks the Mac, which takes a moment.
	g.Traffic.setConfig(n.Config)
	return g
}

// Guest runs one Linux guest as a child process, the go-workspace command line
// tool. Terminals and radio commands join it over its control socket.
type Guest struct {
	Config

	lending  sync.Mutex
	identity Identity           // with lending
	unlend   context.CancelFunc // ends the use of the keys; with lending
	rerouted func()             // the browser's traffic takes another way now

	op     sync.Mutex // held while starting, stopping or pausing
	boots  int        // how often it has started; with mu
	booted Settings   // what it was last asked to start with; with mu

	linkOp sync.Mutex // held while connecting or disconnecting

	addonOp sync.Mutex // held while an add-on is installed, started or removed

	sharing  sync.Mutex
	unshared map[string]string // why a shared folder is not there; with sharing

	Traffic  traffic
	forwards forwards
	jobs     jobs
	doors    doors

	routerOp sync.Mutex // held while `wifi phone` starts or stops
	router   *router    // only changed with routerOp held

	mu     sync.Mutex // guards the fields below
	status Status
	proc   *Process
	net    Net
	link   *wifiLink // only changed with linkOp held
	wifi   WiFi

	network      string // the Access setting that the guest was started with
	holdRouter   bool   // `wifi connect` has the routes, or the guest is ending
	phoneProblem string // what `wifi phone` could not set
}

// Process is one run of the guest.
type Process struct {
	dir      string         // private folder that holds the control socket
	stdin    io.WriteCloser // closing it ends the guest
	kill     func() error
	Pid      int
	log      *applog.Run   // gvx's output for this run; nil if it could not be opened
	kubePort int           // where the Mac reaches the k3s API
	done     chan struct{} // closed when the process has ended

	localPorts localPorts
	serving    served

	proxyOp   sync.Mutex
	proxyRuns bool                      // with proxyOp
	runProxy  func() (*exec.Cmd, error) // starts what listens on browserSocket; nil if something already does
}

func (p *Process) Socket() string { return filepath.Join(p.dir, "guest.sock") }

// ProfileSocket leads to the Go profiles of the helper.
func (p *Process) ProfileSocket() string { return filepath.Join(p.dir, "pprof.sock") }

// proxySocket leads to the SOCKS proxy that `wifi connect` serves.
func (p *Process) proxySocket() string { return filepath.Join(p.dir, "proxy.sock") }

// dockerSocket leads to the Docker of the guest.
func (p *Process) dockerSocket() string { return filepath.Join(p.dir, "docker.sock") }

// browserSocket leads to a proxy that follows the guest's routes.
func (p *Process) browserSocket() string { return filepath.Join(p.dir, "browser.sock") }

// dialBrowser connects to the proxy that follows the guest's routes. Browser
// tabs and port forwards use it; it starts with the first of them.
func (p *Process) dialBrowser() (net.Conn, error) {
	if err := p.needProxy(); err != nil {
		return nil, err
	}
	return net.Dial("unix", p.browserSocket())
}

func (p *Process) needProxy() error {
	p.proxyOp.Lock()
	defer p.proxyOp.Unlock()
	if p.proxyRuns || p.runProxy == nil {
		return nil
	}
	cmd, err := p.runProxy()
	if err != nil {
		return err
	}
	p.proxyRuns = true
	go func() { // it ends with the guest, or is started again
		cmd.Wait()
		p.proxyOp.Lock()
		p.proxyRuns = false
		p.proxyOp.Unlock()
	}()
	return nil
}

// startProxy runs `wifi proxy` and returns when it takes connections.
func (g *Guest) startProxy(p *Process) (*exec.Cmd, error) {
	cmd := g.Command(context.Background(), p, "wifi", "proxy", browserProxyInGuest)
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return nil, err
	}
	late := time.AfterFunc(proxyTimeout, func() { cmd.Process.Kill() })
	defer late.Stop()
	if _, err := out.Read(make([]byte, 16)); err != nil { // "ready"
		cmd.Process.Kill()
		cmd.Wait()
		return nil, errors.New("the proxy for browser tabs and ports did not start")
	}
	return cmd, nil
}

// Locate finds the command line tool and the guest image of this program.
func Locate() (tool, image string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", "", err
	}
	tool, image = partsNear(exe)
	for _, f := range []string{tool, image} {
		if _, err := os.Stat(f); err != nil {
			return "", "", fmt.Errorf("a part of go-workspace is missing, build or install it again: %w", err)
		}
	}
	return tool, image, nil
}

// firstProcess ends when its input does. The app holds the other end of that
// pipe, so the guest goes away with the app, even after a crash. The shell that
// waits for cat also collects every process whose parent has ended, such as
// those that Docker and k3s leave behind. With cat alone they stay as zombies.
var firstProcess = []string{"sh", "-c", "exec 3<&0; cat <&3 >/dev/null & wait $!"}

// Compatible lets guests run without the hypervisor of Windows. Then nothing but
// their own good behaviour keeps their programs from Windows, so only the user
// may switch it on.
var Compatible atomic.Bool

// runArgs returns the command line that boots a guest.
func (g *Guest) runArgs(s Settings, p *Process) ([]string, error) {
	// kagent's agent-substrate starts each agent with runsc in here. That needs
	// nftables, and Linux's rule that process 1 cannot kill itself.
	args := []string{"run", "-i", "--nftables", "--protect-init", "--watch-network", "--allow-bind-attach", "--pull=never", "--cache-dir", g.Cache,
		"--volume-dir", g.Volumes(), "--control-socket", p.Socket(),
		"-p", "unix:" + p.proxySocket() + ":unix:" + proxyInGuest,
		"-p", "unix:" + p.browserSocket() + ":unix:" + browserProxyInGuest}
	if Compatible.Load() {
		args = append(args, "--allow-unconfined-systrap") // only if there is no hypervisor
	}
	if g.ID != "" {
		args = append(args, "--hostname="+g.ID+".sandbox")
	}
	args = append(args, g.addonArgs(p, s.Network != "none")...)
	if !s.Adapter {
		args = append(args, "--usb=none")
	}
	switch s.Network {
	case "open":
	case "local":
		subnets, err := g.currentNet().localSubnets()
		if err != nil {
			return nil, err
		}
		args = append(args, "--local-subnet="+subnets)
	case "internet":
		args = append(args, "--net=nat,isolate-lan")
	case "none":
		args = append(args, "--net=none")
	default:
		return nil, fmt.Errorf("unknown network setting %q", s.Network)
	}
	return append(append(args, g.Image), firstProcess...), nil
}

// Status returns the current state.
func (g *Guest) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.status
}

func (g *Guest) set(s Status, p *Process) {
	g.mu.Lock()
	g.status, g.proc = s, p
	g.mu.Unlock()
	g.Changed(s)
}

func (g *Guest) Current() *Process {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.proc
}

func (g *Guest) currentNet() Net {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.net
}

// SetNet keeps n and passes it to the running guest, the WiFi connection and
// the phone link.
func (g *Guest) SetNet(n Net) error {
	g.mu.Lock()
	g.net = n
	l := g.link
	g.mu.Unlock()
	err := g.Traffic.setConfig(g.phoneConfig(context.Background()))
	if l != nil {
		io.WriteString(l.stdin, n.paths()+"\n") // fails only if it is ending
	}
	g.syncRouter()
	return err
}

// networkNow is the Access setting that the guest runs with.
func (g *Guest) networkNow() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return cmp.Or(g.network, "open")
}

// Start boots the guest with s, replacing a running one, and returns when it
// is ready for commands.
func (g *Guest) Start(s Settings) error {
	before := g.boot(nil)
	g.op.Lock()
	defer g.op.Unlock()
	if g.startedSince(before, s) {
		return nil // the window and the command line asked at the same time
	}
	asked := s
	g.stop()
	g.set(Status{State: "starting", Adapter: s.Adapter}, nil)
	err := g.start(s, false)
	if errors.Is(err, errNoAdapter) && s.Adapter {
		log.Printf("workspace %s: the adapter is not plugged in; starting without it", g.ID)
		s.Adapter = false // all but WiFi works without it
		err = g.start(s, true)
	}
	if err != nil {
		log.Printf("workspace %s: did not start: %v", g.ID, err)
		g.set(Status{State: "stopped", Error: err.Error()}, nil)
		return err
	}
	g.boot(&asked)
	return nil
}

// boot notes a start with s, if there is one, and returns the number of starts.
func (g *Guest) boot(s *Settings) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s != nil {
		g.boots++
		g.booted = *s
	}
	return g.boots
}

// startedSince reports whether the guest runs with s after a start that ended
// later than the one with the number before.
func (g *Guest) startedSince(before int, s Settings) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.boots != before && g.booted == s && g.proc != nil
}

// errNoAdapter is the answer if the adapter is asked for but not plugged in.
var errNoAdapter = errors.New("The USB adapter is not plugged in.")

func (g *Guest) start(s Settings, missing bool) error {
	g.mu.Lock()
	g.network, g.holdRouter = s.Network, false
	g.mu.Unlock()
	g.Traffic.setConfig(g.phoneConfig(context.Background()))
	if err := errors.Join(os.MkdirAll(g.Folder, 0o700), os.MkdirAll(g.Volumes(), 0o700)); err != nil {
		return err
	}
	if err := g.beforeUpdate(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "go-workspace-")
	if err != nil {
		return err
	}
	p := &Process{dir: dir, done: make(chan struct{})}
	p.runProxy = func() (*exec.Cmd, error) { return g.startProxy(p) }
	args, err := g.runArgs(s, p)
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	cmd := g.helper(context.Background(), args...)
	cmd.Env = append(applog.GuestEnv(), profile.HelperEnv(p.ProfileSocket())...)
	if p.log, err = applog.OpenRun(g.ID); err != nil {
		log.Printf("workspace %s: guest log: %v", g.ID, err) // it starts anyway
	}
	p.log.Note("starting: %s", applog.CommandLine(cmd))
	p.log.Note("settings: adapter=%t network=%s; GVX_DEBUG_LOG=%s GVX_STRACE=%s", s.Adapter, s.Network,
		cmp.Or(os.Getenv("GVX_DEBUG_LOG"), applog.GvxLevel), os.Getenv("GVX_STRACE"))
	stderr := &Tail{Max: 4096}
	cmd.Stderr = io.MultiWriter(stderr, p.log, g.watchPorts(p))
	p.stdin, err = cmd.StdinPipe()
	if err == nil {
		err = g.Traffic.watch(cmd, g.TrafficChanged)
	}
	if err != nil {
		p.log.Note("the helper did not start: %v", err)
		p.log.Ended(nil, err, 0, false)
		os.RemoveAll(dir)
		return err
	}
	p.kill, p.Pid = cmd.Process.Kill, cmd.Process.Pid
	p.log.Note("helper pid %d", p.Pid)
	started := time.Now()
	go func() {
		err := cmd.Wait()
		asked := g.Current() != p
		p.log.Ended(cmd.ProcessState, err, time.Since(started), asked)
		os.RemoveAll(dir)
		close(p.done)
		// Report an end that nobody asked for.
		if !asked {
			why := Explain(stderr.String())
			if why == "The guest stopped." && cmd.ProcessState != nil && !cmd.ProcessState.Exited() {
				why = "The guest stopped: " + cmd.ProcessState.String() + "." // signal: killed
			}
			log.Printf("workspace %s: the guest ended unexpectedly after %s (%v): %s; log %s",
				g.ID, time.Since(started).Round(time.Second), cmd.ProcessState, why, p.log.Where())
			g.set(Status{State: "stopped", Error: why}, nil)
		}
	}()

	deadline := time.Now().Add(bootTimeout)
	for {
		// Opening the device lets the network policy tell programs apart.
		if g.Command(context.Background(), p, "sh", "-c", "true </dev/netwatch").Run() == nil {
			g.mountAll(p)
			if err := g.openDoor(p); err != nil {
				log.Print("Docker socket: ", err) // Docker works in the workspace itself
			}
			if err := g.openKube(p); err != nil {
				log.Print("port for kubectl: ", err)
			}
			p.log.Note("ready after %s", time.Since(started).Round(time.Millisecond))
			log.Printf("workspace %s: running, helper pid %d, log %s", g.ID, p.Pid, p.log.Where())
			g.set(Status{State: "running", Adapter: s.Adapter, Missing: missing}, p)
			g.syncRouter()
			return nil
		}
		select {
		case <-p.done:
			if why := Explain(stderr.String()); why == errNoAdapter.Error() {
				return errNoAdapter
			} else {
				return errors.New(why)
			}
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			p.log.Note("not ready after %s; stopping it", bootTimeout)
			p.end()
			return errors.New("the guest did not start in time")
		}
	}
}

// Stop shuts the guest down and waits for it to end.
func (g *Guest) Stop() {
	g.op.Lock()
	defer g.op.Unlock()
	g.stop()
}

func (g *Guest) stop() {
	p := g.Current()
	if p == nil {
		return
	}
	g.mu.Lock()
	g.holdRouter = true
	g.mu.Unlock()
	if g.Status().State == "paused" { // programs can only end while they run
		if err := g.lifecycle(p, "unpause"); err != nil {
			p.log.Note("resuming before the stop: %v", err)
		}
	}
	g.Disconnect()
	g.stopRouter()
	g.set(Status{State: "stopped"}, nil)
	p.log.Note("stopping: the app asked")
	g.halt(p)
	p.end()
}

// Pause stops all programs of the guest where they are, and its network. They
// keep their memory, and go on with Resume.
func (g *Guest) Pause() error { return g.change("pause", "running", "paused") }

// Resume lets the programs of a paused guest go on.
func (g *Guest) Resume() error { return g.change("unpause", "paused", "running") }

// change takes the guest from one state to another. It does nothing if the
// guest is in that state already.
func (g *Guest) change(command, from, to string) error {
	g.op.Lock()
	defer g.op.Unlock()
	p, s := g.Current(), g.Status()
	if p != nil && s.State == to {
		return nil
	}
	if p == nil || s.State != from {
		return fmt.Errorf("the workspace is %s, not %s", s.State, from)
	}
	if err := g.lifecycle(p, command); err != nil {
		return err
	}
	p.log.Note("%s: the app asked", to)
	g.mu.Lock()
	same := g.proc == p // it can end by itself at any time
	if same {
		g.status.State = to
		s = g.status
	}
	g.mu.Unlock()
	if !same {
		return errors.New("the guest stopped")
	}
	g.Changed(s)
	return nil
}

// lifecycle runs pause or unpause on the guest of p.
func (g *Guest) lifecycle(p *Process, command string) error {
	ctx, cancel := context.WithTimeout(context.Background(), pauseTimeout)
	defer cancel()
	stderr := &Tail{Max: 4096}
	cmd := g.helper(ctx, command, "-S", p.Socket())
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return errors.New(Explain(cmp.Or(stderr.String(), err.Error())))
	}
	return nil
}

// halt gives the programs in containers time to finish.
func (g *Guest) halt(p *Process) {
	ctx, cancel := context.WithTimeout(context.Background(), haltTimeout)
	defer cancel()
	g.Command(ctx, p, "addon", "halt").Run() // without it, they end with the guest
}

func (p *Process) end() {
	p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(stopTimeout):
		p.log.Note("did not end %s after its input closed; killing it", stopTimeout)
		p.kill()
		<-p.done
	}
}

// Command prepares argv to run inside the guest.
func (g *Guest) Command(ctx context.Context, p *Process, argv ...string) *exec.Cmd {
	return g.helper(ctx, append([]string{"exec", "-S", p.Socket(), "--"}, argv...)...)
}

// Scan lists the networks that the adapter hears.
func (g *Guest) Scan(ctx context.Context) (json.RawMessage, error) {
	return g.radio(ctx, "scan", "-json")
}

// Info describes the adapter.
func (g *Guest) Info(ctx context.Context) (json.RawMessage, error) {
	return g.radio(ctx, "info", "-json")
}

func (g *Guest) radio(ctx context.Context, args ...string) (json.RawMessage, error) {
	p := g.Current()
	if p == nil {
		return nil, errors.New("the guest is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	cmd := g.Command(ctx, p, append([]string{"wifi"}, args...)...)
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errors.New("the adapter took too long to answer")
	}
	if err != nil {
		return nil, errors.New(Explain(stderr.String()))
	}
	if !json.Valid(out) {
		return nil, errors.New("the adapter command returned no usable answer")
	}
	return out, nil
}

// Conn is the part of a Wails stream that a terminal uses.
type Conn interface {
	Context() context.Context
	Send([]byte) error
	Receive() ([]byte, error)
}

// Frames from the window start with one of these bytes. Frames to the window
// are plain terminal output.
const (
	FrameInput  = 0 // the rest is what the user typed
	FrameResize = 1 // the rest is columns and rows, two big-endian uint16
	FrameOpen   = 2 // the rest is WORKSPACE/PROJECT; always the first frame
)

// Terminal connects c to a new shell in dir until either side ends.
func (g *Guest) Terminal(c Conn, dir string) error {
	p := g.Current()
	if p == nil {
		return errors.New("the guest is not running")
	}
	args := []string{"-S", p.Socket(), "-w", dir, "-e", "TERM=xterm-256color", "-e", "HOME=/root"}
	if Compatible.Load() {
		args = append(args, "-e", "GO_WORKSPACE_LIGHT=1") // see guest/zsh/light.zsh
	}
	args = append(args, "--", "/bin/sh", "-c", "exec $(command -v zsh || command -v bash || echo /bin/sh) -l")
	if framed {
		return attach(c, g.helper(c.Context(), append([]string{"attach"}, args...)...), startFramed, func() {})
	}
	return Attach(c, g.helper(c.Context(), append([]string{"exec", "-i", "-t"}, args...)...))
}

// Attach runs cmd in a terminal of its own that c shows, until either side ends.
func Attach(c Conn, cmd *exec.Cmd) error { return AttachTo(c, cmd, func() {}) }

// AttachTo is Attach, and calls started when cmd has a process.
func AttachTo(c Conn, cmd *exec.Cmd, started func()) error {
	return attach(c, cmd, startTerminal, started)
}

func attach(c Conn, cmd *exec.Cmd, start func(cmd *exec.Cmd, cols, rows uint16) (terminal, error), started func()) error {
	tty, err := start(cmd, 80, 24)
	if err != nil {
		return err
	}
	started()
	defer context.AfterFunc(c.Context(), func() { tty.Close() })()
	go func() {
		for {
			frame, err := c.Receive()
			if err != nil {
				return
			}
			handleFrame(tty, frame)
		}
	}()
	SendAll(c, tty)
	tty.Close() // hangs up on the client if it is still there
	tty.Wait()
	return nil
}

// SendAll sends what r has to c until one of them ends. Send keeps the slice, so
// each gets its own, no larger than what was read: the queue behind Send counts
// the bytes in it, not the buffer that they came from.
func SendAll(c Conn, r io.Reader) {
	buf := make([]byte, 16<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 && c.Send(bytes.Clone(buf[:n])) != nil || err != nil {
			return
		}
	}
}

// terminal is what a program sees as its screen and keyboard. Close hangs up on
// the program, and Wait returns when it has ended.
type terminal interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Wait() error
}

func handleFrame(tty terminal, frame []byte) {
	if len(frame) == 0 {
		return
	}
	switch body := frame[1:]; frame[0] {
	case FrameInput:
		tty.Write(body)
	case FrameResize:
		if len(body) == 4 {
			tty.Resize(binary.BigEndian.Uint16(body), binary.BigEndian.Uint16(body[2:]))
		}
	}
}

// Explain turns the tool's error output into a sentence for the window.
func Explain(stderr string) string {
	switch {
	case strings.Contains(stderr, "usb: device not found"):
		return errNoAdapter.Error()
	case strings.Contains(stderr, "claimed by another process"), strings.Contains(stderr, "resource busy"):
		return "The USB adapter is in use. Disconnect, or stop the other program or terminal."
	case strings.Contains(stderr, "Windows Hypervisor Platform"):
		return "Linux needs the Windows Hypervisor Platform, which is off."
	}
	var last string
	for line := range strings.Lines(stderr) {
		if line = strings.TrimSpace(line); line != "" && !kernelNoise(line) {
			last = line
		}
	}
	if last == "" {
		return "The guest stopped."
	}
	return strings.TrimPrefix(last, "wifi: ")
}

// kernelNoise says whether a line of the helper is one of the notes that it
// and gvx's kernel log (GVX_DEBUG_LOG) print on every run. They are in the run
// log, but never the reason that a guest stopped.
func kernelNoise(line string) bool {
	for _, p := range []string{"rungvx: platform=", "rungvx: publishing ", "EXEC: ", "PERF: ", "Watchdog ", "Starting watchdog", "Stopping watchdog",
		"Setting up checkpoint files", "Failed to pre-map MemoryFile"} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// helper returns a command of the helper program. If that is gone, as after the
// app was moved or replaced while it runs, the command fails before a fork: Go
// ends the new process with exit, in which Apple's libraries crash. macOS then
// reports a crash of the app every few seconds.
func (g *Guest) helper(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, g.Tool, args...)
	noWindow(cmd)
	if _, err := os.Stat(g.Tool); err != nil && cmd.Err == nil {
		cmd.Err = errors.New("a part of the app is missing, it was moved or replaced: quit go-workspace and open it again")
	}
	return cmd
}

// Tail keeps the last bytes written to it.
type Tail struct {
	mu  sync.Mutex
	Max int
	buf bytes.Buffer
}

func (t *Tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(b)
	if n := t.buf.Len() - t.Max; n > 0 {
		t.buf.Next(n)
	}
	return len(b), nil
}

func (t *Tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

const (
	ProjectsInGuest = "/projects"
	projectsVolume  = "go-wifi-projects:" + ProjectsInGuest
	CommandTimeout  = 20 * time.Second
)

var ProjectName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// ProjectDir returns the folder of a project in the guest.
func ProjectDir(name string) (string, error) {
	if !ProjectName.MatchString(name) {
		return "", errors.New("this is not the name of a project")
	}
	return path.Join(ProjectsInGuest, name), nil
}

// Workdir is where a shell for a project starts.
func Workdir(name string) string {
	dir, err := ProjectDir(name)
	if err != nil {
		return "/root"
	}
	return dir
}
