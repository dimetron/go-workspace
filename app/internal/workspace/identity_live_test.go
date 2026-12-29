package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-workspace/app/internal/guest"
	"go-workspace/app/internal/keychain"
)

// TestLiveIdentity uses an agent, a key and settings of its own.
func TestLiveIdentity(t *testing.T) {
	if os.Getenv("GO_WORKSPACE_LIVE") == "" {
		t.Skip("set GO_WORKSPACE_LIVE=1 to start a guest")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "id") // sockets need a short path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket, key := filepath.Join(dir, "agent"), filepath.Join(dir, ".ssh/key")
	t.Setenv("HOME", dir)
	t.Setenv("SSH_AUTH_SOCK", socket)
	old := guest.SshSettings
	guest.SshSettings = func(context.Context) ([]byte, error) { return []byte("identityagent SSH_AUTH_SOCK\n"), nil }
	defer func() { guest.SshSettings = old }()
	agent := exec.Command("ssh-agent", "-D", "-a", socket)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { agent.Process.Kill(); agent.Wait() }()
	time.Sleep(300 * time.Millisecond)
	mac := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %s", name, out)
		}
	}
	os.Mkdir(filepath.Join(dir, ".ssh"), 0o700)
	mac("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "live test", "-f", key)
	mac("ssh-add", "-q", key)
	os.WriteFile(filepath.Join(dir, ".ssh/config"), []byte("Host short\n  HostName host.example.com\n  IdentityFile "+key+"\n"), 0o600)
	os.WriteFile(filepath.Join(dir, ".gitconfig"), []byte("[user]\nname = Test\nemail = t@example.com\nsigningkey = "+key+".pub\n[gpg]\nformat = ssh\n[commit]\ngpgsign = true\n"), 0o600)

	w := New(Config{
		Tool: filepath.Join(root, "go-workspace"), Image: filepath.Join(root, "linux/image.tar"), Cache: dir,
		File: filepath.Join(dir, "workspaces.json"), Passwords: &keychain.Memory{},
	})
	if err := w.Load(); err != nil {
		t.Fatal(err)
	}
	defer w.StopAll()
	if err := w.Start(FirstWorkspace, guest.Settings{Network: "none"}); err != nil {
		t.Fatal(err)
	}
	sh := func(script string) string {
		out, err := w.output(t.Context(), FirstWorkspace, "bash", "-lc", script+" 2>&1; true")
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if out := sh("ssh-add -l"); strings.Contains(out, "live test") {
		t.Fatal("keys without being asked for: ", out)
	}
	got, err := w.SetIdentity(t.Context(), FirstWorkspace, true)
	if err != nil || got.Error != "" || len(got.Keys) != 1 || got.User != "Test <t@example.com>" {
		t.Fatalf("%+v, %v", got, err)
	}
	time.Sleep(500 * time.Millisecond)
	if out := sh("ssh-add -l"); !strings.Contains(out, "live test") {
		t.Error(out)
	}
	if out := sh("ssh -G short | grep -E '^(hostname|identityfile|identityagent)'"); !strings.Contains(out, "host.example.com") || !strings.Contains(out, "/etc/ssh/go-workspace/key.pub") || !strings.Contains(out, guest.AgentInGuest) {
		t.Error(out)
	}
	out := sh("cd /projects && git init -q r && cd r && git commit -q --allow-empty -m x; echo \"t@example.com $(cut -d' ' -f1,2 /etc/ssh/go-workspace/key.pub)\" >/tmp/s; git -c gpg.ssh.allowedSignersFile=/tmp/s log --format='%an %G?'")
	if strings.TrimSpace(out) != "Test G" {
		t.Error("the commit: ", out)
	}
	// The copy of ~/.ssh/config, which must not break ssh.
	os.WriteFile(filepath.Join(dir, ".ssh/config"), []byte("# my own words\nHost short\n  HostName host.example.com\n  IdentityFile "+key+"\nHost *\n  UseKeychain yes\n  IdentityAgent \"~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock\"\n"), 0o600)
	if got, err := w.SetSSHConfig(t.Context(), FirstWorkspace, true); err != nil || !got.Copied || got.CopyError != "" || got.Error != "" {
		t.Fatalf("%+v, %v", got, err)
	}
	if out := sh("grep -c 'my own words' ~/.ssh/config; ssh-keygen -lf /etc/ssh/go-workspace/key.pub >/dev/null || echo bad key; ssh -G short | grep -E '^(hostname|identityfile|identityagent)'"); !strings.HasPrefix(out, "1\n") || !strings.Contains(out, "host.example.com") || !strings.Contains(out, "/etc/ssh/go-workspace/key.pub") || !strings.Contains(out, guest.AgentInGuest) {
		t.Error("with the copy: ", out)
	}
	w.SetSSHConfig(t.Context(), FirstWorkspace, false)
	if out := sh("ls -A ~/.ssh /run/go-workspace-ssh"); strings.Contains(out, "config") {
		t.Error("the copy is still there: ", out)
	}
	sh("echo '# of the workspace' >~/.ssh/config")
	if got, _ := w.SetSSHConfig(t.Context(), FirstWorkspace, true); got.Copied || !strings.Contains(got.CopyError, "of its own") {
		t.Errorf("%+v", got)
	}
	if out := sh("cat ~/.ssh/config; rm ~/.ssh/config"); out != "# of the workspace\n" {
		t.Error("the file of the workspace: ", out)
	}
	if out := sh("grep -rls 'PRIVATE KEY' /etc /root /run/go-workspace-ssh 2>/dev/null"); out != "" {
		t.Error("a private key: ", out)
	}

	// It comes back with the next start, and goes away at once when switched off.
	w.Stop(FirstWorkspace)
	if err := w.Start(FirstWorkspace, guest.Settings{Network: "none"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if out := sh("ssh-add -l; head -2 ~/.ssh/config"); !strings.Contains(out, "live test") || !strings.Contains(out, "my own words") {
		t.Error("after a restart: ", out)
	}
	if _, err := w.SetIdentity(t.Context(), FirstWorkspace, false); err != nil {
		t.Fatal(err)
	}
	if out := sh("ssh-add -l; cat /etc/gitconfig ~/.ssh/config; pgrep -fl 'wifi agent'"); strings.Contains(out, "live test") || strings.Contains(out, "Test") || strings.Contains(out, "my own words") || strings.Contains(out, "wifi agent") {
		t.Error("still there: ", out)
	}
}
