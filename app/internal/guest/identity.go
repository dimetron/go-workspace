package guest

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go-workspace/internal/sshagent"
)

// Identity is what a workspace may use of the user's identity on this Mac: the
// keys in the SSH agent, and the settings of git and ssh. Private keys, tokens
// and commands of the Mac are never given to it.
type Identity struct {
	On    bool     `json:"on"`
	Agent string   `json:"agent"` // for example, "1Password"
	Keys  []string `json:"keys"`  // their comments
	User  string   `json:"user"`  // the author of commits
	// Copied says that ~/.ssh/config is there, and CopyError why it is not.
	Copied    bool   `json:"copied"`
	CopyError string `json:"copyError,omitempty"`
	Error     string `json:"error,omitempty"`
}

const (
	AgentInGuest    = "/run/ssh-agent.sock"
	onePasswordPath = "Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
	keysInGuest     = "etc/ssh/go-workspace"
	sshConfigGuest  = "etc/ssh/ssh_config.d/go-workspace.conf"
)

// Lent says what the guest uses now.
func (g *Guest) Lent() Identity {
	g.lending.Lock()
	defer g.lending.Unlock()
	return g.identity
}

// Lend changes what the guest uses. With config it also gets a copy of
// ~/.ssh/config.
func (g *Guest) Lend(ctx context.Context, on, config bool) Identity {
	g.lending.Lock()
	defer g.lending.Unlock()
	if g.unlend != nil {
		g.unlend()
		g.unlend = nil
	}
	g.identity = Identity{On: on}
	p := g.Current()
	if p == nil {
		return g.identity
	}
	remove := g.Command(ctx, p, "rm", "-rf", AgentInGuest, "/"+keysInGuest, "/"+sshConfigGuest, "/etc/ssh/ssh_known_hosts", "/etc/gitconfig")
	unlink := g.Command(ctx, p, "sh", "-c", unlinkSSHCopy)
	if err := errors.Join(remove.Run(), unlink.Run()); err != nil {
		g.identity.Error = "The settings in the workspace could not be changed."
		return g.identity
	}
	if !on {
		return g.identity
	}
	home, err := os.UserHomeDir()
	if err != nil {
		g.identity.Error = err.Error()
		return g.identity
	}
	files := identityFiles(home, gitSettings(ctx))
	g.identity.User = files.user
	if config {
		if copied, err := sshCopy(home, files.files); err != nil {
			g.identity.CopyError = err.Error()
		} else {
			maps.Copy(files.files, copied)
			g.identity.Copied = true
		}
	}
	cmd := g.input(ctx, p, "tar", "-x", "-C", "/")
	cmd.Stdin = bytes.NewReader(files.tar())
	if err := cmd.Run(); err != nil {
		g.identity.Error, g.identity.Copied = "The settings could not be copied into the workspace.", false
		return g.identity
	}
	if g.identity.Copied {
		if err := g.Command(ctx, p, "sh", "-c", linkSSHCopy).Run(); err != nil {
			g.identity.Copied, g.identity.CopyError = false, "the copy could not be put in place"
			if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 9 {
				g.identity.CopyError = "the workspace has a ~/.ssh/config of its own, which stays in use. Rename it there to use the copy"
			}
		}
	}
	socket, keys, err := findAgent(ctx, home)
	if err != nil {
		g.identity.Error = err.Error()
		return g.identity
	}
	g.identity.Agent, g.identity.Keys = agentName(socket), keys
	relay, stop := context.WithCancel(context.Background())
	cmd = g.input(relay, p, helperInGuest, "agent", AgentInGuest)
	in, err := cmd.StdoutPipe()
	if err == nil {
		out, perr := cmd.StdinPipe()
		if err = errors.Join(perr, cmd.Start()); err == nil {
			go func() {
				sshagent.Relay(in, out, func() (net.Conn, error) { return dialAgent(socket) })
				stop()
				cmd.Wait()
			}()
		}
	}
	if err != nil {
		stop()
		g.identity.Error = "The keys could not be offered to the workspace."
		return g.identity
	}
	g.unlend = stop
	return g.identity
}

// input is like command, for a program that reads its standard input.
func (g *Guest) input(ctx context.Context, p *Process, argv ...string) *exec.Cmd {
	return g.helper(ctx, append([]string{"exec", "-i", "-S", p.Socket(), "--"}, argv...)...)
}

// findAgent looks for the SSH agent as ssh on this Mac does: first the one in
// its configuration, then the one of the session. It prefers one with keys.
func findAgent(ctx context.Context, home string) (socket string, keys []string, err error) {
	var sockets []string
	if out, err := SshSettings(ctx); err == nil {
		sockets = append(sockets, identityAgent(string(out), home))
	}
	sockets = append(sockets, os.Getenv("SSH_AUTH_SOCK"), systemAgent, filepath.Join(home, onePasswordPath))
	for _, s := range sockets {
		if s == "" {
			continue
		}
		c, err := dialAgent(s)
		if err != nil {
			continue
		}
		c.SetDeadline(time.Now().Add(time.Minute)) // somebody may have to unlock it
		list, err := sshagent.Keys(c)
		c.Close()
		if err == nil && (socket == "" || len(list) > 0) {
			socket, keys = s, list
		}
		if len(keys) > 0 {
			return socket, keys, nil
		}
	}
	if socket == "" {
		return "", nil, errors.New("No SSH agent answers on " + HostName + noAgentHint)
	}
	return "", nil, errors.New("The SSH agent of " + HostName + " has no keys. Unlock 1Password, or add a key with ssh-add.")
}

// identityAgent finds the agent in the output of ssh -G.
func identityAgent(settings, home string) string {
	for line := range strings.Lines(settings) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if key != "identityagent" || value == "none" || value == "SSH_AUTH_SOCK" {
			continue
		}
		if name, ok := strings.CutPrefix(value, "$"); ok {
			return os.Getenv(strings.Trim(name, "{}"))
		}
		return inHome(strings.Trim(value, `"`), home)
	}
	return ""
}

func inHome(path, home string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

func agentName(socket string) string {
	switch {
	case strings.Contains(socket, "1password"):
		return "1Password"
	case strings.Contains(strings.ToLower(socket), "secretive"):
		return "Secretive"
	}
	return "the SSH agent of " + HostName
}

// guestFiles are the files for the workspace, by path.
type guestFiles struct {
	files map[string]string
	user  string
}

func (f guestFiles) tar() []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: keysInGuest + "/", Mode: 0o755})
	for name, text := range f.files {
		w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text))})
		w.Write([]byte(text))
	}
	w.Close()
	return b.Bytes()
}

func identityFiles(home string, git [][2]string) guestFiles {
	f := guestFiles{files: map[string]string{}}
	c := sshConfig{home: home, keys: f.files}
	c.read(filepath.Join(home, ".ssh/config"), "", 0)
	f.files[sshConfigGuest] = "# From ~/.ssh/config of the Mac. Rewritten at each start.\n" +
		c.out.String() + "Host *\n  IdentityAgent " + AgentInGuest + "\n"
	if known, err := os.ReadFile(filepath.Join(home, ".ssh/known_hosts")); err == nil {
		f.files["etc/ssh/ssh_known_hosts"] = string(known)
	}
	f.files["etc/gitconfig"], f.user = gitConfig(git, home)
	return f
}

// sshConfig takes over what makes sense in a workspace. Everything that it
// does not know is left out, such as commands to run on the Mac.
type sshConfig struct {
	home string
	keys map[string]string // public keys, by path in the guest
	out  strings.Builder
}

var sshOptions = []string{
	"hostname", "user", "port", "proxyjump", "hostkeyalias", "identitiesonly", "addressfamily", "compression",
	"connecttimeout", "connectionattempts", "serveraliveinterval", "serveralivecountmax", "stricthostkeychecking",
	"preferredauthentications", "kexalgorithms", "ciphers", "macs", "hostkeyalgorithms", "pubkeyacceptedalgorithms",
	"requesttty", "loglevel", "tcpkeepalive",
}

var sshLine = regexp.MustCompile(`^\s*([A-Za-z0-9]+)(?:\s*=\s*|\s+)(.*?)\s*$`)

// read adds the file at path. scope is the Host line that it is included from.
func (c *sshConfig) read(path, scope string, depth int) {
	text, err := os.ReadFile(path)
	if err != nil || depth > 8 {
		return
	}
	outer, skip := scope, false
	for line := range strings.Lines(string(text)) {
		m := sshLine.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
		if m == nil {
			continue
		}
		key, value := strings.ToLower(m[1]), m[2]
		switch {
		case key == "host":
			scope, skip = "Host "+value+"\n", false
			c.out.WriteString(scope)
		case key == "match":
			skip = true // its conditions can be commands
		case skip:
		case key == "include":
			for _, pattern := range strings.Fields(value) {
				pattern = inHome(strings.Trim(pattern, `"`), c.home)
				if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(c.home, ".ssh", pattern)
				}
				files, _ := filepath.Glob(pattern)
				for _, f := range files {
					c.read(f, scope, depth+1)
				}
			}
		case key == "identityfile":
			if name := c.publicKey(value); name != "" {
				c.out.WriteString("  IdentityFile " + name + "\n")
			}
		case slices.Contains(sshOptions, key):
			c.out.WriteString("  " + m[1] + " " + value + "\n")
		}
	}
	if depth > 0 {
		if outer == "" {
			outer = "Host *\n"
		}
		c.out.WriteString(outer) // what follows the Include belongs to this again
	}
}

var notInFileName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// publicKey copies the public half of a key. ssh finds the other in the agent.
func (c *sshConfig) publicKey(path string) string {
	path = strings.NewReplacer("%d", c.home, "${HOME}", c.home).Replace(strings.Trim(path, `"`))
	path = inHome(path, c.home)
	text, err := os.ReadFile(strings.TrimSuffix(path, ".pub") + ".pub")
	if err != nil || !isPublicKey(string(text)) {
		return ""
	}
	name := notInFileName.ReplaceAllString(strings.TrimSuffix(filepath.Base(path), ".pub"), "-") + ".pub"
	for n := 2; c.keys[keysInGuest+"/"+name] != "" && c.keys[keysInGuest+"/"+name] != string(text); n++ {
		name = fmt.Sprintf("%d-%s", n, name)
	}
	c.keys[keysInGuest+"/"+name] = string(text)
	return "/" + keysInGuest + "/" + name
}

func isPublicKey(s string) bool {
	return regexp.MustCompile(`^(ssh|ecdsa|sk)-[a-z0-9@.-]+ [A-Za-z0-9+/=]+`).MatchString(s)
}

// gitSettings reads the user's settings, with included files.
func gitSettings(ctx context.Context) (list [][2]string) {
	cmd := exec.CommandContext(ctx, "git", "config", "--global", "--includes", "--list", "-z")
	cmd.Dir = "/"
	out, _ := cmd.Output()
	for item := range strings.SplitSeq(string(out), "\x00") {
		if key, value, ok := strings.Cut(item, "\n"); ok {
			list = append(list, [2]string{key, value})
		}
	}
	return list
}

// Not here: credential helpers, headers and proxies can have secrets, and
// hooks, editors and signing programs are commands of the Mac.
var gitOptions = regexp.MustCompile(`^(user\.(name|email|useconfigonly)|init\.defaultbranch|(pull|push|fetch|rebase|rerere|branch|tag|merge|diff|log|status|column|color|blame|commit|advice|submodule)\.[a-z]+|color\.[a-z]+\.[a-z]+|alias\..+|url\..+\.(insteadof|pushinsteadof))$`)

var gitCommands = regexp.MustCompile(`^(diff\.external|commit\.template|commit\.gpgsign|tag\.gpgsign|merge\.tool|diff\.tool|diff\.orderfile|blame\.ignorerevsfile)$`)

// gitConfig writes the settings for the workspace. Commits are signed there if
// the user signs with an SSH key.
func gitConfig(list [][2]string, home string) (text, user string) {
	last := map[string]string{}
	for _, s := range list {
		last[s[0]] = s[1]
	}
	if last["gpg.format"] == "ssh" {
		key := strings.TrimPrefix(last["user.signingkey"], "key::")
		if !isPublicKey(key) {
			b, _ := os.ReadFile(strings.TrimSuffix(inHome(key, home), ".pub") + ".pub")
			key = strings.TrimSpace(string(b))
		}
		if isPublicKey(key) {
			list = append(slices.Clone(list), [2]string{"user.signingkey", "key::" + key}, [2]string{"gpg.format", "ssh"},
				[2]string{"commit.gpgsign", last["commit.gpgsign"]}, [2]string{"tag.gpgsign", last["tag.gpgsign"]})
			list = slices.DeleteFunc(list, func(s [2]string) bool { return s[1] == "" })
		} else {
			key = ""
		}
		last["key"] = key
	}
	signing := []string{"user.signingkey", "gpg.format", "commit.gpgsign", "tag.gpgsign"}
	var b strings.Builder
	b.WriteString("# From ~/.gitconfig of the Mac. Rewritten at each start.\n")
	for i, s := range list {
		key, value := s[0], s[1]
		if slices.Contains(signing, key) {
			// The last ones are those that were added above.
			if last["key"] == "" || slices.ContainsFunc(list[i+1:], func(t [2]string) bool { return t[0] == key }) {
				continue
			}
		} else if !gitOptions.MatchString(key) || gitCommands.MatchString(key) || HasPassword(key) || HasPassword(value) {
			continue
		}
		section, name := key[:strings.LastIndex(key, ".")], key[strings.LastIndex(key, ".")+1:]
		if first, sub, ok := strings.Cut(section, "."); ok {
			section = first + ` "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(sub) + `"`
		}
		value = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(value)
		fmt.Fprintf(&b, "[%s]\n\t%s = \"%s\"\n", section, name, value)
	}
	user = last["user.name"]
	if mail := last["user.email"]; mail != "" {
		user = strings.TrimSpace(user + " <" + mail + ">")
	}
	return b.String(), user
}

// HasPassword finds addresses such as https://TOKEN@example.com.
func HasPassword(s string) bool {
	return regexp.MustCompile(`https?://[^/\s]*@|://[^/\s@]*:[^/\s@]*@`).MatchString(s)
}
