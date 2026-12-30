// Package profile serves the Go profiles (pprof) of the app and of the helper
// of each running workspace, all on one port of this Mac.
package profile

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/http/pprof"
	"net/netip"
	"os"
	"strconv"
	"sync/atomic"
	"time"
	"unsafe"
)

// The app tells each helper where to offer its profiles, and which port of the
// Mac the guest must not reach because the app serves all profiles there.
const (
	SocketEnv = "GO_WORKSPACE_PPROF_SOCKET"
	PortEnv   = "GO_WORKSPACE_PPROF_PORT"
)

var port atomic.Uint32

// HelperEnv returns the environment of a helper that offers its profiles on
// socket. Call it after Serve.
func HelperEnv(socket string) []string {
	return []string{SocketEnv + "=" + socket, PortEnv + "=" + strconv.Itoa(int(port.Load()))}
}

// ClosedPort returns the port of PortEnv, or 0 for none.
func ClosedPort() uint16 {
	n, _ := strconv.ParseUint(os.Getenv(PortEnv), 10, 16)
	return uint16(n)
}

// Handler serves the profiles of this process below /debug/pprof/.
func Handler() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	mux.HandleFunc("GET /debug/heap-address", func(rw http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(rw, "%d", uintptr(unsafe.Pointer(inHeap)))
	})
	return mux
}

// inHeap is an object in the Go heap, which stays there.
var inHeap = new([64]byte)

// HeapAddress asks the helper at socket for an address in its Go heap, by
// which the app tells the heap from the memory of the Linux programs.
func HeapAddress(socket string) (uint64, error) {
	c := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket)
	}}}
	r, err := c.Get("http://helper/debug/heap-address")
	if err != nil {
		return 0, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("the helper answers %s", r.Status)
	}
	var n uint64
	_, err = fmt.Fscan(r.Body, &n)
	return n, err
}

// OfferOnSocket serves the profiles of a helper on the socket that the app
// named, if it did. The folder of the socket is private to the user.
func OfferOnSocket() error {
	path := os.Getenv(SocketEnv)
	if path == "" {
		return nil
	}
	os.Unsetenv(SocketEnv)
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	go serve(l, Handler())
	return nil
}

// Serve offers the profiles of the app on address, which must be one that only
// this Mac reaches, and those of the workspace
// ID below /workspace/ID/. socket finds the socket of its helper.
func Serve(address string, socket func(id string) (string, error)) (net.Listener, error) {
	l, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	at := l.Addr().(*net.TCPAddr)
	if !at.IP.IsLoopback() {
		l.Close()
		return nil, fmt.Errorf("%s is open to other computers; use 127.0.0.1", address)
	}
	port.Store(uint32(at.Port))
	mux := Handler()
	mux.HandleFunc("GET /workspace/{id}/debug/pprof/", func(rw http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		path, err := socket(id)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusNotFound)
			return
		}
		t := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		}}
		p := &httputil.ReverseProxy{Transport: t, Director: func(r *http.Request) { r.URL.Scheme, r.URL.Host = "http", "helper" }}
		http.StripPrefix("/workspace/"+id, p).ServeHTTP(rw, r)
	})
	go serve(l, onlyLocal(mux))
	return l, nil
}

func serve(l net.Listener, h http.Handler) {
	(&http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}).Serve(l)
}

// onlyLocal refuses what a web page in a browser of this Mac asks for: one that
// makes its own name lead here, or that just points at the port.
func onlyLocal(h http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		ip, err := netip.ParseAddr(host)
		site := r.Header.Get("Sec-Fetch-Site")
		if host != "localhost" && (err != nil || !ip.IsLoopback()) || site != "" && site != "none" && site != "same-origin" {
			http.Error(rw, "only for programs on this Mac", http.StatusForbidden)
			return
		}
		h.ServeHTTP(rw, r)
	})
}
