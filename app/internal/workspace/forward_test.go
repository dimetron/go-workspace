package workspace

import (
	"cmp"
	"context"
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
	"testing"
	"time"

	"go-workspace/app/internal/guest"
)

const testCluster = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: web}
spec:
  serviceName: web
  replicas: 1
  selector: {matchLabels: {app: web}}
  template:
    metadata: {labels: {app: web}}
    spec:
      terminationGracePeriodSeconds: 0
      containers:
      - name: web
        image: busybox:1.37
        command: [sh, -c, "mkdir /w; head -c 300000 /dev/zero | tr '\\0' x > /w/index.html; exec httpd -f -p 8080 -h /w"]
        ports: [{name: http, containerPort: 8080}]
        readinessProbe: {tcpSocket: {port: 8080}, periodSeconds: 1}
---
apiVersion: v1
kind: Service
metadata: {name: web}
spec:
  selector: {app: web}
  ports: [{name: http, port: 18089, targetPort: 8080}]
`

// TestLiveForward installs k3s in a workspace of its own and uses its ports.
func TestLiveForward(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to install k3s in a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"),
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	began := time.Now()
	if err := w.AddOn(ctx, id, "k3s", "start"); err != nil {
		t.Fatal(err)
	}
	t.Logf("k3s is ready after %v", time.Since(began).Round(time.Second))
	shell := func(script string) {
		t.Helper()
		if out, err := w.output(ctx, id, "bash", "-c", script); err != nil {
			t.Fatalf("%s: %s %v", script, out, err)
		}
	}
	ready := func() {
		t.Helper()
		for range 90 {
			if _, err := w.output(ctx, id, "kubectl", "wait", "--for=condition=Ready", "pod/web-0", "--timeout=2s"); err == nil {
				return
			}
			time.Sleep(time.Second)
		}
		out, _ := w.output(ctx, id, "kubectl", "describe", "pod/web-0")
		t.Fatalf("the test pod is not ready: %s", out)
	}
	shell("kubectl apply -f - <<'E'" + testCluster + "E")
	ready()

	service := guest.Port{Kind: "service", Namespace: "default", Name: "web", Port: 18089, Label: "http", Scheme: "http"}
	pod := guest.Port{Kind: "pod", Namespace: "default", Name: "web-0", Port: 8080, Label: "http", Scheme: "http"}
	ports, err := w.Ports(ctx, id)
	if err != nil || !slices.Contains(ports.Ports, service) || !slices.Contains(ports.Ports, pod) {
		t.Fatalf("%+v %v", ports, err)
	}
	t.Logf("%d ports to choose from", len(ports.Ports))
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(local int) error {
		r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", local))
		if err != nil {
			return err
		}
		defer r.Body.Close()
		if b, err := io.ReadAll(r.Body); err != nil || len(b) != 300000 {
			return fmt.Errorf("%d bytes, %v", len(b), err)
		}
		return nil
	}

	toService, err := w.Forward(ctx, id, service, 0)
	if err != nil {
		t.Fatal(err)
	}
	if toService.Local != service.Port {
		t.Errorf("chose port %d although %d was free", toService.Local, service.Port)
	}
	if again, err := w.Forward(ctx, id, service, 0); err != nil || again.Local == service.Port {
		t.Errorf("with the port in use: %+v %v", again, err)
	} else if err := get(again.Local); err != nil {
		t.Error(err)
	} else {
		w.StopForward(id, again.Local)
	}
	if _, err := w.Forward(ctx, id, service, toService.Local); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Errorf("a port in use: %v", err)
	}
	toPod, err := w.Forward(ctx, id, pod, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range []guest.Forward{toPod, toService} {
		name, local := to.Kind, to.Local
		began := time.Now()
		var wg sync.WaitGroup
		for range 100 {
			wg.Go(func() {
				if err := get(local); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			})
		}
		wg.Wait()
		t.Logf("100 connections at once to the %s: %v", name, time.Since(began).Round(time.Millisecond))
	}
	if addresses, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addresses {
			if ip := a.(*net.IPNet).IP; ip.To4() != nil && !ip.IsLoopback() {
				if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), fmt.Sprint(toService.Local)), time.Second); err == nil {
					c.Close()
					t.Error("the port is open to the network")
				}
			}
		}
	}

	// The replacement has the same name and another address.
	shell("kubectl delete pod web-0 --wait=true")
	ready()
	for _, to := range []guest.Forward{toPod, toService} {
		name, local := to.Kind, to.Local
		began := time.Now()
		if err := get(local); err != nil {
			t.Errorf("%s after a restart of its pod: %v", name, err)
		}
		t.Logf("%s after a restart: %v", name, time.Since(began).Round(time.Millisecond))
	}

	shell("kubectl delete statefulset web --wait=true; kubectl wait --for=delete pod/web-0 --timeout=15s")
	if get(toPod.Local) == nil {
		t.Error("a deleted pod answers")
	}
	ports, err = w.Ports(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range ports.Forwards {
		t.Logf("port %d: %q", f.Local, f.Problem)
		if f.Local == toPod.Local && !strings.Contains(f.Problem, "not found") {
			t.Errorf("no reason is given: %+v", f)
		}
	}

	closed := func(local int) bool {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", local), time.Second)
		if err == nil {
			c.Close()
		}
		return err != nil
	}
	w.StopForward(id, toPod.Local)
	if !closed(toPod.Local) || closed(toService.Local) {
		t.Error("stopping one forward did not close that one only")
	}
	if err := w.AddOn(ctx, id, "k3s", "stop"); err != nil {
		t.Fatal(err)
	}
	if !closed(toService.Local) {
		t.Error("the port is open although k3s has stopped")
	}
	if err := w.AddOn(ctx, id, "k3s", "start"); err != nil {
		t.Fatal(err)
	}
	if toService, err = w.Forward(ctx, id, service, 0); err != nil {
		t.Fatal(err)
	}

	// A kept one opens again with the workspace, and answers when the cluster does.
	shell("kubectl apply -f - <<'E'" + testCluster + "E")
	ready()
	if err := w.KeepForward(id, toService.Local, true); err != nil {
		t.Fatal(err)
	}
	w.StopAll()
	if err := w.SetAutoStart(id, "k3s", true); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(id, guest.Settings{Network: "open"}); err != nil {
		t.Fatal(err)
	}
	began = time.Now()
	for err = get(toService.Local); err != nil && time.Since(began) < 3*time.Minute; err = get(toService.Local) {
		time.Sleep(time.Second)
	}
	t.Logf("the kept forward answers %v after the start: %v", time.Since(began).Round(time.Second), err)
	if err != nil {
		t.Error("the kept forward does not answer:", err)
	}
	g, err := w.Guest(id)
	if err != nil {
		t.Fatal(err)
	}
	tab := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(_ context.Context, _, to string) (net.Conn, error) {
		c, err := g.BrowserProxy()
		if err != nil {
			return nil, err
		}
		host, port, _ := net.SplitHostPort(to)
		n, _ := strconv.Atoi(port)
		c.Write(append(append([]byte{5, 1, 0, 5, 1, 0, 3, byte(len(host))}, host...), byte(n>>8), byte(n)))
		answer := make([]byte, 12)
		if _, err := io.ReadFull(c, answer); err != nil || answer[3] != 0 {
			return nil, fmt.Errorf("answer %v, %v", answer, err)
		}
		return c, nil
	}}}
	shell(`printf 'HTTP/1.0 200 OK\r\nContent-Length: 7\r\n\r\ninside\n' >/tmp/answer; setsid socat TCP-LISTEN:18077,bind=127.0.0.1,fork,reuseaddr SYSTEM:"cat /tmp/answer" >/dev/null 2>&1 & sleep 1`)
	for address, size := range map[string]int{fmt.Sprintf("http://shop.localhost:%d/", toService.Local): 300000, "http://shop.localhost:18077/": len("inside\n")} {
		r, err := tab.Get(address)
		if err != nil {
			t.Errorf("%s in a browser tab: %v", address, err)
			continue
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if len(b) != size {
			t.Errorf("%s in a browser tab: %s, %d bytes", address, r.Status, len(b))
		}
	}
	w.StopAll()
	for range 20 {
		if closed(toService.Local) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("the port is open although the workspace has stopped")
}
