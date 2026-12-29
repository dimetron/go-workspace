// Package addons reads the state of Docker, k3s, the registry and Tailscale
// inside the Linux guest. The app asks every few seconds, so this talks to their
// sockets itself: a script that starts docker, kubectl and jq for each answer
// costs seconds of CPU time. The script guest/addon still starts and stops them.
package addons

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Status is the answer of `addon status`.
type Status struct {
	Docker    Docker    `json:"docker"`
	K3s       K3s       `json:"k3s"`
	Registry  Registry  `json:"registry"`
	Tailscale Tailscale `json:"tailscale"`
}

// The State of the first three is absent, stopped, starting or running.

type Docker struct {
	State      string      `json:"state"`
	Version    string      `json:"version"`
	Shared     bool        `json:"shared"` // its images are those of k3s
	Containers []Container `json:"containers"`
}

type Container struct {
	Name    string `json:"name"`
	Image   string `json:"image"`
	Status  string `json:"status"`
	Ports   string `json:"ports"`
	Running bool   `json:"running"`
}

type K3s struct {
	State   string `json:"state"`
	Version string `json:"version"`
	Nodes   []Node `json:"nodes"`
	Pods    []Pod  `json:"pods"`
}

type Node struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Pod struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	OK        bool   `json:"ok"`
}

type Registry struct {
	State   string  `json:"state"`
	Version string  `json:"version"`
	Address string  `json:"address"`
	Images  []Image `json:"images"`
}

type Image struct {
	Name string   `json:"name"`
	Tags []string `json:"tags"`
}

// Tailscale is stopped, starting, login or running.
type Tailscale struct {
	State     string   `json:"state"`
	Name      string   `json:"name,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
}

// Paths says where guest/addon keeps its files.
type Paths struct {
	Run, Proc, Markers, Shared string
	Docker, Tailscale          string // sockets
	Kubeconfig, Registry       string
	RegistryVersion            string
}

// Guest returns the paths in a workspace.
func Guest(registryVersion string) Paths {
	return Paths{
		Run: "/run", Proc: "/proc", Markers: "/etc/apk/cache", Shared: "/var/lib/docker/containerd/.shared",
		Docker: "/var/run/docker.sock", Tailscale: "/run/tailscale/tailscaled.sock",
		Kubeconfig: "/etc/rancher/k3s/k3s.yaml", Registry: "http://127.0.0.1:5000",
		RegistryVersion: registryVersion,
	}
}

// patience is how long one service may take. A program that runs and does not
// answer counts as starting.
const patience = 10 * time.Second

// Read asks all at once, so that a slow one does not hold up the others twice.
func (p Paths) Read(ctx context.Context) Status {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	var s Status
	var all sync.WaitGroup
	all.Go(func() { s.Docker = p.docker(ctx) })
	all.Go(func() { s.K3s = p.k3s(ctx) })
	all.Go(func() { s.Registry = p.registry(ctx) })
	all.Go(func() { s.Tailscale = p.tailscale(ctx) })
	all.Wait()
	return s
}

// state is that of an add-on which does not answer yet, with the time of its start.
func (p Paths) state(name string) (string, time.Time) {
	file := filepath.Join(p.Run, "addon-"+name+".pid")
	if pid, err := os.ReadFile(file); err == nil && p.alive(strings.TrimSpace(string(pid))) {
		if info, err := os.Stat(file); err == nil {
			return "starting", info.ModTime()
		}
	}
	if _, err := os.Stat(p.marker(name)); err == nil {
		return "stopped", time.Time{}
	}
	return "absent", time.Time{}
}

func (p Paths) marker(name string) string { return filepath.Join(p.Markers, ".addon-"+name) }

// alive is false for a zombie, and for a file without a number.
func (p Paths) alive(pid string) bool {
	if _, err := strconv.Atoi(pid); err != nil {
		return false
	}
	status, err := os.ReadFile(filepath.Join(p.Proc, pid, "status"))
	if err != nil {
		return false
	}
	_, state, found := strings.Cut(string(status), "\nState:")
	return found && !strings.HasPrefix(strings.TrimSpace(state), "Z")
}

func (p Paths) docker(ctx context.Context) Docker {
	d := Docker{Containers: []Container{}}
	d.State, _ = p.state("docker")
	if _, err := os.Stat(p.Shared); err == nil {
		d.Shared = true
	}
	if d.State != "starting" {
		return d
	}
	c := unixClient(p.Docker)
	defer c.CloseIdleConnections()
	var version struct{ Version string }
	var list []struct {
		Names                []string
		Image, State, Status string
		Ports                []port
	}
	if get(ctx, c, "http://docker/version", &version) != nil || get(ctx, c, "http://docker/containers/json?all=1", &list) != nil {
		return d
	}
	d.State, d.Version = "running", version.Version
	for _, l := range list {
		name := ""
		if len(l.Names) > 0 {
			name = strings.TrimPrefix(l.Names[0], "/")
		}
		d.Containers = append(d.Containers, Container{name, l.Image, l.Status, showPorts(l.Ports), l.State == "running"})
	}
	return d
}

func (p Paths) k3s(ctx context.Context) K3s {
	k := K3s{Nodes: []Node{}, Pods: []Pod{}}
	var since time.Time
	k.State, since = p.state("k3s")
	if k.State != "absent" {
		release, _ := os.ReadFile(p.marker("k3s"))
		k.Version = strings.TrimSpace(string(release))
	}
	if k.State != "starting" {
		return k
	}
	server, c, err := kubeClient(p.Kubeconfig)
	if err != nil {
		return k
	}
	defer c.CloseIdleConnections()
	// Version 0 is what the API server has in memory. Its database is not asked.
	const cached = "?resourceVersion=0"
	var nodes nodeList
	var pods podList
	if get(ctx, c, server+"/api/v1/nodes"+cached, &nodes) != nil || !nodes.ready(since) ||
		get(ctx, c, server+"/api/v1/namespaces/default/serviceaccounts/default"+cached, &struct{}{}) != nil || // pods need it
		get(ctx, c, server+"/api/v1/pods"+cached, &pods) != nil {
		return k
	}
	k.State = "running"
	for _, n := range nodes.Items {
		k.Nodes = append(k.Nodes, Node{n.Metadata.Name, n.Status.NodeInfo.KubeletVersion})
	}
	k.Pods = pods.show()
	return k
}

type meta struct{ Namespace, Name string }

type nodeList struct {
	Items []struct {
		Metadata meta
		Status   struct {
			NodeInfo   struct{ KubeletVersion string }
			Conditions []struct {
				Type, Status      string
				LastHeartbeatTime time.Time
			}
		}
	}
}

// ready reports whether the first node has said so since k3s started. The
// database still has what it said in the last run.
func (l nodeList) ready(since time.Time) bool {
	if len(l.Items) == 0 {
		return false
	}
	for _, c := range l.Items[0].Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True" && !c.LastHeartbeatTime.Before(since.Truncate(time.Second))
		}
	}
	return false
}

type podList struct {
	Items []struct {
		Metadata meta
		Status   struct {
			Phase             string
			ContainerStatuses []struct {
				Ready bool
				State struct{ Waiting struct{ Reason string } }
			}
		}
	}
}

func (l podList) show() []Pod {
	pods := make([]Pod, 0, len(l.Items))
	for _, i := range l.Items {
		pod := Pod{i.Metadata.Namespace, i.Metadata.Name, i.Status.Phase, i.Status.Phase == "Running" || i.Status.Phase == "Succeeded"}
		waits := false
		for _, c := range i.Status.ContainerStatuses {
			if reason := c.State.Waiting.Reason; reason != "" && !waits {
				pod.Status, waits = reason, true
			}
			if !c.Ready && i.Status.Phase == "Running" {
				pod.OK = false
			}
		}
		pods = append(pods, pod)
	}
	slices.SortFunc(pods, func(a, b Pod) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return pods
}

// kubeClient reads the administrator's access that k3s writes.
func kubeClient(file string) (server string, c *http.Client, err error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return "", nil, err
	}
	value := map[string]string{} // each of these is there once
	for line := range strings.Lines(string(text)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ": "); ok {
			value[strings.TrimPrefix(k, "- ")] = strings.Trim(v, `"`)
		}
	}
	data := func(key string) []byte {
		b, e := base64.StdEncoding.DecodeString(value[key])
		err = errors.Join(err, e)
		return b
	}
	ca, cert, key := data("certificate-authority-data"), data("client-certificate-data"), data("client-key-data")
	if err != nil {
		return "", nil, err
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return "", nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) || value["server"] == "" {
		return "", nil, errors.New("the access file of k3s is not complete")
	}
	return value["server"], &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}},
	}}, nil
}

func (p Paths) registry(ctx context.Context) Registry {
	r := Registry{Address: "localhost:5000", Images: []Image{}}
	r.State, _ = p.state("registry")
	if r.State != "absent" {
		r.Version = p.RegistryVersion
	}
	if r.State != "starting" {
		return r
	}
	c := &http.Client{Transport: &http.Transport{}}
	defer c.CloseIdleConnections()
	var catalog struct{ Repositories []string }
	if get(ctx, c, p.Registry+"/v2/_catalog?n=1000", &catalog) != nil {
		return r
	}
	r.State = "running"
	for _, name := range catalog.Repositories {
		var i Image
		if get(ctx, c, p.Registry+"/v2/"+name+"/tags/list", &i) == nil && len(i.Tags) > 0 {
			slices.Sort(i.Tags)
			r.Images = append(r.Images, Image{name, i.Tags})
		}
	}
	return r
}

// tailscale asks the service of the workspace at its socket. A search for its
// process would also find those in pods and containers.
func (p Paths) tailscale(ctx context.Context) Tailscale {
	c := unixClient(p.Tailscale)
	defer c.CloseIdleConnections()
	var s struct {
		BackendState string
		TailscaleIPs []string
		Self         struct{ DNSName string }
	}
	err := get(ctx, c, "http://local-tailscaled.sock/localapi/v0/status?peers=false", &s)
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ECONNREFUSED):
		return Tailscale{State: "stopped"}
	case err != nil:
		return Tailscale{State: "starting"}
	}
	t := Tailscale{"login", strings.TrimSuffix(s.Self.DNSName, "."), s.TailscaleIPs}
	if s.BackendState == "Running" {
		t.State = "running"
	}
	return t
}

func unixClient(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
	}}
}

func get(ctx context.Context, c *http.Client, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	if err := json.NewDecoder(res.Body).Decode(into); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, res.Body) // so that the connection can be used again
	return err
}
