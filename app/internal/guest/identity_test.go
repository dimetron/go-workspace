package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl test\n"

func TestSSHConfig(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".ssh/conf.d"), 0o700)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(home, ".ssh", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config", `
Host work
	HostName git.example.com
	Include conf.d/*
	IdentityFile ~/.ssh/work
	ProxyCommand /opt/tool %h
	IdentitiesOnly yes
Match exec "touch /tmp/x"
	User never
Host *
	IdentityAgent "~/Library/some.sock"
	UseKeychain yes
	ForwardAgent yes
	ServerAliveInterval=60
`)
	write("conf.d/one", "User me\nHost other\n  Port 2222\n")
	write("work", "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRET\n")
	write("work.pub", publicKey)
	f := identityFiles(home, nil)
	want := `# From ~/.ssh/config of the Mac. Rewritten at each start.
Host work
  HostName git.example.com
  User me
Host other
  Port 2222
Host work
  IdentityFile /etc/ssh/go-workspace/work.pub
  IdentitiesOnly yes
Host *
  ServerAliveInterval 60
Host *
  IdentityAgent /run/ssh-agent.sock
`
	if got := f.files[sshConfigGuest]; got != want {
		t.Errorf("got\n%s", got)
	}
	if f.files[keysInGuest+"/work.pub"] != publicKey {
		t.Error("no public key")
	}
	if strings.Contains(string(f.tar()), "SECRET") {
		t.Error("the private key is in it")
	}
}

func TestGitConfig(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "k.pub"), []byte(publicKey), 0o600)
	list := [][2]string{
		{"user.name", `A "B" \ C`}, {"user.email", "a@example.com"}, {"user.signingkey", "~/k"}, {"gpg.format", "ssh"},
		{"commit.gpgsign", "true"}, {"gpg.ssh.program", "/Applications/1Password.app/op-ssh-sign"},
		{"credential.helper", "osxkeychain"}, {"http.https://x/.extraheader", "Authorization: SECRET"},
		{"url.git@github.com:.insteadof", "https://github.com/"}, {"url.https://SECRET@github.com/.insteadof", "gh:"},
		{"alias.st", "status -sb"}, {"core.hookspath", "/Users/a"}, {"diff.external", "difft"}, {"pull.rebase", "true"},
	}
	text, user := gitConfig(list, home)
	if user != `A "B" \ C <a@example.com>` {
		t.Error(user)
	}
	file := filepath.Join(home, "out")
	os.WriteFile(file, []byte(text), 0o600)
	out, err := exec.Command("git", "config", "--file", file, "--list").Output()
	want := `user.name=A "B" \ C
user.email=a@example.com
url.git@github.com:.insteadof=https://github.com/
alias.st=status -sb
pull.rebase=true
user.signingkey=key::` + strings.TrimSpace(publicKey) + `
gpg.format=ssh
commit.gpgsign=true
`
	if err != nil || string(out) != want {
		t.Errorf("%v, got\n%s", err, out)
	}
	list[3][1] = "openpgp"
	if text, _ := gitConfig(list, home); strings.Contains(text, "sign") {
		t.Error("signing without a key: ", text)
	}
}

func TestIdentityAgent(t *testing.T) {
	t.Setenv("MY_AGENT", "/x")
	for in, want := range map[string]string{
		"user a\nidentityagent ~/a b.sock\n": "/h/a b.sock",
		"identityagent SSH_AUTH_SOCK\n":      "",
		"identityagent $MY_AGENT\n":          "/x",
		"identityagent none":                 "",
		"port 22\n":                          "",
	} {
		if got := identityAgent(in, "/h"); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
