package guest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHCopy(t *testing.T) {
	home := t.TempDir()
	if _, err := sshCopy(home, map[string]string{}); err == nil {
		t.Error("no error without a config")
	}
	os.MkdirAll(filepath.Join(home, ".ssh/conf.d"), 0o700)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(home, ".ssh", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config", `# mine
Include conf.d/* ~/.orbstack/ssh/config
Include "~/.ssh/1Password/config"

Host work
	HostName git.example.com
	IdentityFile ~/.ssh/work
	IdentityFile ~/.ssh/secret
	ProxyCommand /opt/tool %h
Host alone
  IdentityAgent none
  ForwardAgent yes
Host *
  IdentityAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
  ForwardAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
  UseKeychain yes
  ControlPath ~/.ssh/cm-%C
`)
	write("conf.d/one", "Host other\n  UseKeychain yes\n  Port 2222\nInclude config\n") // includes the first one again
	// As 1Password writes its bookmarks: only public halves are on the disk.
	os.Mkdir(filepath.Join(home, ".ssh/1Password"), 0o700)
	write("1Password/config", "Match Host bookmark\n  IdentitiesOnly yes\n  IdentityFile \"%d/.ssh/1Password/my key.pub\"\n")
	write("1Password/my key.pub", publicKey)
	write("work", "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRET\n")
	write("work.pub", publicKey)
	write("secret", "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRET\n")
	write("other", "not included")
	keys := map[string]string{}
	files, err := sshCopy(home, keys)
	if err != nil {
		t.Fatal(err)
	}
	want := `# A copy of ~/.ssh/config of the Mac, made again at each start. Changes here get lost.
# mine
Include /run/go-workspace-ssh/conf.d/* ~/.orbstack/ssh/config
Include /run/go-workspace-ssh/1Password/config

Host work
	HostName git.example.com
	IdentityFile /etc/ssh/go-workspace/work.pub
	# no public key on the Mac: IdentityFile ~/.ssh/secret
	ProxyCommand /opt/tool %h
Host alone
  IdentityAgent none
  ForwardAgent yes
Host *
  IdentityAgent /run/ssh-agent.sock
  ForwardAgent /run/ssh-agent.sock
  # only on the Mac: UseKeychain yes
  # only on the Mac: ControlPath ~/.ssh/cm-%C
`
	if got := files["run/go-workspace-ssh/config"]; got != want {
		t.Errorf("got\n%s", got)
	}
	if got := files["run/go-workspace-ssh/conf.d/one"]; got != "Host other\n  # only on the Mac: UseKeychain yes\n  Port 2222\nInclude /run/go-workspace-ssh/config\n" {
		t.Errorf("got\n%s", got)
	}
	if got := files["run/go-workspace-ssh/1Password/config"]; got != "Match Host bookmark\n  IdentitiesOnly yes\n  IdentityFile /etc/ssh/go-workspace/my-key.pub\n" {
		t.Errorf("got\n%s", got)
	}
	if len(files) != 3 || len(keys) != 2 {
		t.Errorf("%d files, %d keys", len(files), len(keys))
	}
	for name, text := range files {
		if strings.Contains(text, "SECRET") {
			t.Errorf("a private key is in %s", name)
		}
	}
}
