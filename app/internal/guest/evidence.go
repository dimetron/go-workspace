package guest

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"go-workspace/internal/netwatch"
)

// ProgramDetails is what is known about one program that used the network: the
// files that ran under its path, and the processes. The latest come first.
type ProgramDetails struct {
	App       string           `json:"app"`
	Files     []ProgramFile    `json:"files"`
	Processes []ProgramProcess `json:"processes"`
	Comparing bool             `json:"comparing"` // the origin of the files follows
}

// ProgramFile is one content of a program's file. More than one for the same
// path means that the file changed, or that containers have their own.
type ProgramFile struct {
	netwatch.File
	First     time.Time `json:"first"`
	Last      time.Time `json:"last"`
	Container bool      `json:"container"` // only containers used it
	// Origin compares it with the image that the app starts workspaces from:
	// image, renamed (the image has it as ImagePath), changed (the image has
	// another file at this path), other, or empty if that cannot be told.
	Origin    string `json:"origin"`
	ImagePath string `json:"imagePath,omitempty"`
}

// ProgramProcess is a process and the hosts that it connected to.
type ProgramProcess struct {
	netwatch.Process
	Hosts []string  `json:"hosts"`
	Last  time.Time `json:"last"`
}

const (
	maxFiles           = 1000
	maxProcesses       = 1000
	maxProcessesShown  = 200
	maxProcessHosts    = 20
	maxMomentProcesses = 8
)

type fileID struct{ app, sha256, problem string }

type processID struct {
	pid                  int32
	started              int64
	app, sha256, command string
}

func idOf(p *netwatch.Process) processID {
	return processID{p.PID, p.Started.UnixNano(), p.App, p.File.SHA256, p.Command}
}

// evidence is about the programs in the list of traffic, and is kept as long.
type evidence struct {
	files     map[fileID]*ProgramFile
	processes map[processID]*ProgramProcess
}

// collect takes what a record tells about processes. The caller holds t.Mu.
func (e *evidence) collect(r netwatch.Record) {
	if e.files == nil {
		e.files, e.processes = map[fileID]*ProgramFile{}, map[processID]*ProgramProcess{}
	}
	for _, p := range r.Processes {
		id := fileID{p.App, p.File.SHA256, p.File.Problem}
		f := e.files[id]
		if f == nil {
			makeRoom(e.files, maxFiles, func(f *ProgramFile) time.Time { return f.Last })
			f = &ProgramFile{First: r.Last, Container: true}
			e.files[id] = f
		}
		f.File, f.Container = p.File, f.Container && p.Container != ""
		if r.Last.After(f.Last) {
			f.Last = r.Last
		}

		known := e.processes[idOf(&p)]
		if known == nil {
			makeRoom(e.processes, maxProcesses, func(p *ProgramProcess) time.Time { return p.Last })
			known = &ProgramProcess{Process: p, Hosts: []string{}}
			e.processes[idOf(&p)] = known
		}
		if r.Last.After(known.Last) {
			known.Last = r.Last
		}
		if !slices.Contains(known.Hosts, r.Host) && len(known.Hosts) < maxProcessHosts {
			known.Hosts = append(slices.Clone(known.Hosts), r.Host) // others may read the old one
		}
	}
}

// makeRoom removes the oldest entry of a full map.
func makeRoom[K comparable, V any](m map[K]V, limit int, last func(V) time.Time) {
	if len(m) < limit {
		return
	}
	var oldest K
	var at time.Time
	for k, v := range m {
		if t := last(v); at.IsZero() || t.Before(at) {
			oldest, at = k, t
		}
	}
	delete(m, oldest)
}

func (m *Moment) madeBy(processes []netwatch.Process) {
	for i := range processes {
		if id := idOf(&processes[i]); !slices.Contains(m.processes, id) {
			m.processes = append(slices.Clone(m.processes), id)
		}
	}
	m.processes = m.processes[max(0, len(m.processes)-maxMomentProcesses):]
}

// Details tells what is known about a program.
func (g *Guest) Details(app string) ProgramDetails {
	out := ProgramDetails{App: app, Files: []ProgramFile{}, Processes: []ProgramProcess{}}
	t := &g.Traffic
	t.Mu.Lock()
	for id, f := range t.files {
		if id.app == app {
			out.Files = append(out.Files, *f)
		}
	}
	for id, p := range t.processes {
		if id.app == app {
			out.Processes = append(out.Processes, *p)
		}
	}
	t.Mu.Unlock()
	slices.SortFunc(out.Files, func(a, b ProgramFile) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.SHA256, b.SHA256))
	})
	slices.SortFunc(out.Processes, func(a, b ProgramProcess) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(b.PID, a.PID))
	})
	out.Processes = out.Processes[:min(len(out.Processes), maxProcessesShown)]
	if len(out.Files) > 0 {
		if image, err := filesOf(g.Image); err == nil && image == nil {
			out.Comparing = true
		} else if err == nil {
			for i := range out.Files {
				image.compare(app, &out.Files[i])
			}
		}
	}
	return out
}

// object is a JSON object without its empty members.
type object map[string]any

func (o object) with(key string, value any, known bool) object {
	if known {
		o[key] = value
	}
	return o
}

// Events writes the history as one JSON object a line, with the field names of
// the Elastic Common Schema, for a SIEM. Each is about one minute, and allowed
// and denied connections are apart.
func (g *Guest) Events(workspace string) (string, error) {
	t := &g.Traffic
	t.Mu.Lock()
	defer t.Mu.Unlock()
	var out strings.Builder
	write := json.NewEncoder(&out)
	write.SetEscapeHTML(false)
	for _, m := range t.history {
		if m.Denied > 0 {
			if err := write.Encode(t.event(workspace, m, "denied", m.Denied)); err != nil {
				return "", err
			}
		}
		if m.Allowed > 0 || m.Denied == 0 {
			if err := write.Encode(t.event(workspace, m, "allowed", m.Allowed)); err != nil {
				return "", err
			}
		}
	}
	return out.String(), nil
}

func (t *traffic) event(workspace string, m Moment, verdict string, count int) object {
	port := strings.Fields(m.Port) // such as tcp 443 phone
	network := object{"direction": "egress"}.with("transport", port[0], port[0] != "")
	destination := object{}.with("ip", m.Address, m.Address != "")
	if _, err := netip.ParseAddr(m.Host); err != nil {
		destination["domain"] = m.Host
	}
	if len(port) > 1 {
		if n, err := strconv.Atoi(port[1]); err == nil {
			destination["port"] = n
		}
	}
	own := object{"connections": count}.with("way_out", port[len(port)-1], len(port) > 2)
	e := object{
		"@timestamp": m.Last.UTC(), "ecs": object{"version": "8.17.0"}, "host": object{"name": workspace},
		"event": object{"kind": "event", "category": []string{"network"}, "type": []string{"connection", verdict},
			"action": "connection-" + verdict, "module": "go-workspace", "provider": "netwatch"},
		"network": network, "destination": destination, "go_workspace": own,
	}
	if verdict == "allowed" {
		e["source"] = object{"bytes": m.Sent}
		destination["bytes"] = m.Received
	}
	if m.App == "" {
		return e
	}
	process := object{"executable": m.App, "name": path.Base(m.App)}.with("hash", object{"sha256": m.SHA256}, m.SHA256 != "")
	e["process"] = process
	var known []*ProgramProcess
	for _, id := range m.processes {
		if p := t.processes[id]; p != nil {
			known = append(known, p)
		}
	}
	// With several processes, it is not known which of them did what.
	if len(known) == 1 && len(m.processes) == 1 {
		p := known[0]
		process["pid"], process["start"], process["user"] = p.PID, p.Started.UTC(), object{"id": strconv.FormatUint(uint64(p.UID), 10)}
		process.with("command_line", p.Command, p.Command != "")
		if len(p.Parents) > 0 {
			process["parent"] = object{"pid": p.Parents[0].PID, "executable": p.Parents[0].App}
		}
		e.with("container", object{"id": p.Container}, p.Container != "")
		own.with("hash_problem", p.File.Problem, p.File.Problem != "")
	} else if len(known) > 0 {
		all := []object{}
		for _, p := range known {
			all = append(all, object{"pid": p.PID, "start": p.Started.UTC(), "user_id": p.UID}.
				with("command_line", p.Command, p.Command != "").with("container_id", p.Container, p.Container != ""))
		}
		own["processes"] = all
	}
	return e
}
