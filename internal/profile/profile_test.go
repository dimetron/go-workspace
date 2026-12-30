package profile

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServe(t *testing.T) {
	dir, err := os.MkdirTemp("", "p") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	helper := filepath.Join(dir, "s")
	t.Setenv(SocketEnv, helper)
	if err := OfferOnSocket(); err != nil {
		t.Fatal(err)
	}
	if n, err := HeapAddress(helper); err != nil || n == 0 {
		t.Errorf("heap address: %x %v", n, err)
	}
	l, err := Serve("127.0.0.1:0", func(id string) (string, error) {
		if id != "main" {
			return "", errors.New("does not run")
		}
		return helper, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, v := range HelperEnv("x") {
		name, value, _ := strings.Cut(v, "=")
		t.Setenv(name, value)
	}
	if got := ClosedPort(); int(got) != l.Addr().(*net.TCPAddr).Port {
		t.Errorf("the helper closes port %d", got)
	}
	if l, err := Serve(":0", nil); err == nil {
		l.Close()
		t.Error("the profiles are open to other computers")
	}
	for _, c := range []struct {
		path, host, site string
		code             int
	}{
		{"/debug/pprof/", "", "", 200},
		{"/debug/pprof/heap?debug=1", "localhost:6060", "none", 200},
		{"/workspace/main/debug/pprof/goroutine?debug=1", "", "", 200},
		{"/workspace/other/debug/pprof/heap", "", "", 404},
		{"/debug/pprof/heap", "evil.example:6060", "", 403},
		{"/debug/pprof/heap", "", "cross-site", 403},
	} {
		r, _ := http.NewRequest(http.MethodGet, "http://"+l.Addr().String()+c.path, nil)
		r.Host = c.host
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.code || c.code == 200 && !strings.Contains(string(b), "goroutine") && !strings.Contains(string(b), "heap profile") {
			t.Errorf("%+v: %d %.80s", c, resp.StatusCode, b)
		}
	}
}
