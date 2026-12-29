package workspace

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"testing"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

// TestLiveHome checks what a restart of a workspace keeps: the home folder and
// the packages that somebody has added.
func TestLiveHome(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "home") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	w := New(Config{
		Tool: cmp.Or(os.Getenv("GO_WORKSPACE_TOOL"), filepath.Join(root, "go-workspace")), Image: cmp.Or(os.Getenv("GO_WORKSPACE_IMAGE"), filepath.Join(root, "linux/image.tar")), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	const id = FirstWorkspace
	sh := func(script string) {
		t.Helper()
		if out, err := w.output(context.Background(), id, "sh", "-ec", script); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
	boot := func() {
		t.Helper()
		if err := w.Start(id, guest.Settings{Network: "internet"}); err != nil {
			t.Fatal(err)
		}
		sh("for i in $(seq 300); do [ -f /run/addon-packages ] && exit; sleep 0.1; done; cat /var/log/packages.log; exit 1")
	}
	boot()
	sh("echo login >/root/.token; test ! -e /usr/bin/figlet; apk add -q figlet; [ \"$(cat /root/.config/go-workspace/packages)\" = figlet ]")
	w.Stop(id)
	boot()
	sh("[ $(cat /root/.token) = login ]; [ $(stat -c %a /root) = 700 ]; test -e /usr/bin/figlet")
	sh("apk del -q figlet; [ ! -s /root/.config/go-workspace/packages ]")
	w.Stop(id)
	boot()
	sh("test ! -e /usr/bin/figlet")
}
