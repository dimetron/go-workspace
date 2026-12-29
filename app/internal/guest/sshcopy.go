package guest

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The copy of ~/.ssh/config is not in the home folder of the workspace, which is
// a volume: it would stay there after the switch is off, and get into snapshots
// and duplicates. A link leads to it.
const (
	sshCopyGuest = "run/go-workspace-ssh"
	sshHomeGuest = "/root/.ssh/config"
)

// onlyOnMac are options that would break ssh in a workspace: Linux does not know
// the first, and the others name files of the Mac.
var onlyOnMac = []string{"usekeychain", "controlpath", "securitykeyprovider", "pkcs11provider", "xauthlocation"}

// sshCopy returns ~/.ssh/config, and what it includes from ~/.ssh, by path in the
// workspace. All lines stay, but those that work only on the Mac are comments. The
// socket of 1Password, or of another agent, becomes the one that lends its keys to
// the workspace, and an IdentityFile the public half of the key, which tells ssh
// which key of the agent to use. keys gets those halves.
func sshCopy(home string, keys map[string]string) (map[string]string, error) {
	c := sshConfig{home: home, keys: keys}
	root := filepath.Join(home, ".ssh")
	files := map[string]string{}
	var copyFile func(name string, depth int) error
	copyFile = func(name string, depth int) error {
		text, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return err
		}
		to := sshCopyGuest + "/" + filepath.ToSlash(name)
		if _, done := files[to]; done || depth > 8 {
			return nil
		}
		files[to] = "" // so that a file that includes itself ends
		var out strings.Builder
		for line := range strings.Lines(string(text)) {
			line = strings.TrimRight(line, "\r\n")
			m := sshLine.FindStringSubmatch(line)
			if m == nil {
				out.WriteString(line + "\n") // empty, or a comment
				continue
			}
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			key, value := strings.ToLower(m[1]), m[2]
			switch {
			case slices.Contains(onlyOnMac, key):
				line = indent + "# only on the Mac: " + strings.TrimSpace(line)
			case key == "identityagent" && !strings.EqualFold(value, "none"),
				key == "forwardagent" && !slices.Contains([]string{"yes", "no"}, strings.ToLower(value)):
				line = indent + m[1] + " " + AgentInGuest
			case key == "identityfile":
				if name := c.publicKey(value); name != "" {
					line = indent + "IdentityFile " + name
				} else if !strings.EqualFold(value, "none") {
					line = indent + "# no public key on the Mac: " + strings.TrimSpace(line)
				}
			case key == "include":
				line = indent + "Include"
				for _, pattern := range strings.Fields(value) {
					full := inHome(strings.Trim(pattern, `"`), home)
					if !filepath.IsAbs(full) {
						full = filepath.Join(root, full)
					}
					within, err := filepath.Rel(root, full)
					if err != nil || !filepath.IsLocal(within) {
						line += " " + pattern // finds nothing there, which ssh ignores
						continue
					}
					line += " /" + sshCopyGuest + "/" + filepath.ToSlash(within)
					found, _ := filepath.Glob(full)
					for _, f := range found {
						if name, err := filepath.Rel(root, f); err == nil {
							copyFile(name, depth+1) // ssh skips what it cannot read, too
						}
					}
				}
			}
			out.WriteString(line + "\n")
		}
		files[to] = out.String()
		return nil
	}
	if err := copyFile("config", 0); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New(HostName + " has no ~/.ssh/config to copy")
		}
		return nil, errors.New("~/.ssh/config of " + HostName + " could not be read")
	}
	const main = sshCopyGuest + "/config"
	files[main] = "# A copy of ~/.ssh/config of the Mac, made again at each start. Changes here get lost.\n" + files[main]
	return files, nil
}

// linkSSHCopy puts the link in place, unless the workspace has a file of its own.
const linkSSHCopy = `mkdir -p -m 700 /root/.ssh
if [ -e ` + sshHomeGuest + ` ] && [ ! -L ` + sshHomeGuest + ` ]; then exit 9; fi
ln -sfn /` + sshCopyGuest + `/config ` + sshHomeGuest

const unlinkSSHCopy = `[ "$(readlink ` + sshHomeGuest + `)" != /` + sshCopyGuest + `/config ] || rm ` + sshHomeGuest + `
rm -rf /` + sshCopyGuest
