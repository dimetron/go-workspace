// Package control is how the command line tool talks to the running app: JSON
// over a Unix socket that only this user can open. The app does the work, so
// its window and the command line always agree.
package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Request is the argument of every method. Each uses the fields it needs.
type Request struct {
	Workspace string `json:"workspace,omitempty"` // an ID or a name
	Project   string `json:"project,omitempty"`   // an ID, a name or an address; in a workspace, a folder
	Name      string `json:"name,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Base      string `json:"base,omitempty"`   // where a new branch starts
	Folder    string `json:"folder,omitempty"` // of the Mac
	ReadOnly  bool   `json:"readOnly,omitempty"`
	Terminal  bool   `json:"terminal,omitempty"` // of a link: it also gives terminals outside the workspaces
	Off       bool   `json:"off,omitempty"`
}

type Workspace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Problem string `json:"problem,omitempty"`
}

// Link lets the app of another computer use the workspaces.
type Link struct {
	ID       string    `json:"id"`
	Address  string    `json:"address"`
	Active   bool      `json:"active"`
	Terminal bool      `json:"terminal"`
	Used     time.Time `json:"used,omitzero"`
	Text     string    `json:"text,omitempty"` // only of a new one: it has the secret
}

// Proxy is a local port into the network of a workspace.
type Proxy struct {
	Address string `json:"address"`
	Problem string `json:"problem,omitempty"`
}

type Project struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	Forge   string `json:"forge,omitempty"`
	Open    int    `json:"openTasks"`
	Tasks   int    `json:"tasks"`
	Synced  string `json:"synced,omitempty"`
}

// Access says whether a service of a workspace may be used.
type Access struct {
	Service string `json:"service"`
	On      bool   `json:"on"`
}

// Share is a folder of the Mac in a workspace.
type Share struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// Checkout is a project folder in a workspace.
type Checkout struct {
	Name   string `json:"name"`
	Branch string `json:"branch"`
	Repo   string `json:"repo,omitempty"` // the folder that a worktree belongs to
}

// Disk is what the app keeps on the disk of the Mac, in bytes.
type Disk struct {
	Total int64 `json:"total"`
	Free  int64 `json:"free"`
	All   Block `json:"all"`
}

// Block is a part of the disk use, made of smaller ones.
type Block struct {
	Name      string  `json:"name"`
	Size      int64   `json:"size"`
	Clean     string  `json:"clean,omitempty"` // what the method clean can do about it
	Workspace string  `json:"workspace,omitempty"`
	Parts     []Block `json:"parts,omitempty"`
}

// Place is where a command runs.
type Place struct {
	Socket string `json:"socket"`
	Dir    string `json:"dir"`
}

type failure struct {
	Error string `json:"error"`
}

// ErrNotRunning means that no app answers.
var ErrNotRunning = errors.New("go-workspace is not running; open the app first, or start the server")

// Socket is where the app listens.
func Socket() (string, error) {
	cache, err := os.UserCacheDir()
	return filepath.Join(cache, "go-workspace", "control.sock"), err
}

// Call runs a method of the app and stores the answer in out, unless it is nil.
func Call(ctx context.Context, socket, method string, in Request, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://app/v1/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	dialed := false
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		dialed = err == nil
		return c, err
	}}
	resp, err := (&http.Client{Transport: transport}).Do(req)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil && !dialed:
		return ErrNotRunning
	case err != nil:
		return errors.New("the app ended before it answered")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Problem(resp)
	}
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer, out)
}

// Method does the work of one request.
type Method func(context.Context, Request) (any, error)

// Listen opens the socket. It takes the place of one that a crashed app left,
// but not of one that another app answers on.
func Listen(socket string) (net.Listener, error) {
	if c, err := net.Dial("unix", socket); err == nil {
		c.Close()
		return nil, errors.New("another go-workspace app answers the command line")
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Handler answers requests with the methods.
func Handler(methods map[string]Method) *http.ServeMux {
	mux := http.NewServeMux()
	for name, method := range methods {
		mux.HandleFunc("POST /v1/"+name, func(rw http.ResponseWriter, r *http.Request) {
			var in Request
			d := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 1<<16))
			d.DisallowUnknownFields()
			err := d.Decode(&in)
			var out any
			if err == nil {
				out, err = method(r.Context(), in)
			}
			Answer(rw, out, err)
		})
	}
	return mux
}

// Answer sends out, or err if there is one.
func Answer(rw http.ResponseWriter, out any, err error) {
	rw.Header().Set("Content-Type", "application/json")
	if err != nil {
		rw.WriteHeader(http.StatusUnprocessableEntity)
		out = failure{err.Error()}
	}
	json.NewEncoder(rw).Encode(out)
}

// Problem reads the error of an answer that is not OK.
func Problem(resp *http.Response) error {
	var f failure
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&f) != nil || f.Error == "" {
		return fmt.Errorf("the app answered %s", resp.Status)
	}
	return errors.New(f.Error)
}

// --- connections that carry bytes, not requests ---

// BufferedConn first returns what was read together with the HTTP headers.
type BufferedConn struct {
	net.Conn
	R *bufio.Reader
}

func (c *BufferedConn) Read(b []byte) (int, error) { return c.R.Read(b) }

func (c *BufferedConn) CloseWrite() error { return CloseWrite(c.Conn) }

// CloseWrite tells the other side of c that nothing more comes, if c can.
func CloseWrite(c any) error {
	if h, ok := c.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return nil
}

// TakeOver ends the use of HTTP on a connection.
func TakeOver(rw http.ResponseWriter) (net.Conn, error) {
	c, buf, err := http.NewResponseController(rw).Hijack()
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: go-workspace\r\n\r\n"); err != nil {
		c.Close()
		return nil, err
	}
	return &BufferedConn{c, buf.Reader}, nil
}

// Relay copies both ways until b has nothing more to say. The caller closes both.
func Relay(a, b io.ReadWriter) {
	go func() {
		io.Copy(b, a)
		CloseWrite(b)
	}()
	io.Copy(a, b)
}

// Connect opens a connection from a workspace to an address, which only the
// network of that workspace may know.
func Connect(ctx context.Context, socket, workspace, address string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, ErrNotRunning
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	q := url.Values{"workspace": {workspace}, "address": {address}}
	req, err := http.NewRequest(http.MethodGet, "http://app/v1/connect?"+q.Encode(), nil)
	if err == nil {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "go-workspace")
		err = req.Write(c)
	}
	var resp *http.Response
	r := bufio.NewReader(c)
	if err == nil {
		resp, err = http.ReadResponse(r, req)
	}
	if err == nil && resp.StatusCode != http.StatusSwitchingProtocols {
		err = Problem(resp)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return &BufferedConn{c, r}, nil
}

// HandleConnect answers Connect.
func HandleConnect(mux *http.ServeMux, open func(workspace, address string) (net.Conn, error)) {
	mux.HandleFunc("GET /v1/connect", func(rw http.ResponseWriter, r *http.Request) {
		out, err := open(r.FormValue("workspace"), r.FormValue("address"))
		if err != nil {
			Answer(rw, nil, err)
			return
		}
		defer out.Close()
		c, err := TakeOver(rw)
		if err != nil {
			return
		}
		defer c.Close()
		Relay(c, out)
	})
}
