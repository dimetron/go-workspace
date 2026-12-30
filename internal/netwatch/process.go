package netwatch

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Process is what is known about the process behind a connection. Its App is
// known at once and is what rules go by. The rest takes a moment to read, and is
// evidence for people: no rule depends on it.
type Process struct {
	// App is the path of the program, or empty if unknown.
	App string `json:"app"`
	// PID is the number in the guest's outermost namespace. It is 0 if several
	// processes of the program could have made the connection: then nothing
	// below is told, rather than something about the wrong one.
	PID     int32     `json:"pid,omitempty"`
	Started time.Time `json:"started,omitzero"`
	UID     uint32    `json:"uid"` // the effective user, as the outermost namespace counts
	Parents []Parent  `json:"parents,omitempty"`
	Details

	ready chan struct{} // closed once Details is set; nil if nothing is awaited
}

// Details is the part of a Process that takes a moment to read.
type Details struct {
	// Command is the command line, shortened and with secrets taken out. The
	// process can change it, so it is a claim and not a fact.
	Command   string `json:"command,omitempty"`
	Container string `json:"container,omitempty"` // the ID of Docker or containerd
	File      File   `json:"file,omitzero"`
}

// Parent is a process above another one.
type Parent struct {
	PID int32  `json:"pid"`
	App string `json:"app"`
}

// File is the executable of a process. It is read through the process, and not
// by its path, where another file can be by now.
type File struct {
	SHA256   string    `json:"sha256,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Modified time.Time `json:"modified,omitzero"`
	Problem  string    `json:"problem,omitempty"` // why there is no hash
}

// NewProcess returns a process whose details follow with Complete.
func NewProcess(p Process) *Process {
	p.ready = make(chan struct{})
	return &p
}

// Complete adds the details. It must be called once.
func (p *Process) Complete(d Details) {
	p.Details = d
	close(p.ready)
}

func (p *Process) complete() bool {
	if p == nil || p.ready == nil {
		return true
	}
	select {
	case <-p.ready:
		return true
	default:
		return false
	}
}

func (p *Process) app() string {
	if p == nil {
		return ""
	}
	return p.App
}

// Same reports whether both are the same run of the same program.
func (p Process) Same(o Process) bool {
	return p.PID == o.PID && p.App == o.App && p.Started.Equal(o.Started) && p.File.SHA256 == o.File.SHA256 && p.Command == o.Command
}

const (
	maxCommand = 1000 // bytes
	hidden     = "[hidden]"
)

var (
	// An option or a variable whose name says that its value is a secret.
	secretName = `[\w.-]*(?:password|passwd|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|cookie)[\w.-]*`
	// --token=x, TOKEN=x, "token": "x", and token=x in an address
	secretValue  = regexp.MustCompile(`(?i)(` + secretName + `["']?\s*[=:]\s*["']?)[^\s"'&;]+`)
	secretOption = regexp.MustCompile(`(?i)^--?` + secretName + `$`)
	// Authorization: Bearer x, and all other headers that carry a login
	secretHeader = regexp.MustCompile(`(?i)((?:authorization|cookie|x-[\w-]*(?:key|token|auth)[\w-]*)\s*[:=]\s*).+`)
	secretScheme = regexp.MustCompile(`(?i)\b((?:bearer|basic)\s+)[\w.~+/=-]{6,}`)
	secretLogin  = regexp.MustCompile(`(\s(?:-u|--user|--proxy-user)[\s=]*)[^\s:]+:\S+`) // in the text of sh -c
	secretInURL  = regexp.MustCompile(`(://)[^/\s@]+@`)
	// Keys that are known by how they begin, and JSON web tokens
	secretItself = regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|sk-|sk_live_|rk_live_|xox[abeoprs]-|AKIA|ASIA|AIza|tskey-|npm_|hf_)[\w-]{8,}|\beyJ[\w-]+\.[\w-]+\.[\w-]*|-----BEGIN [\s\S]*`)
	// Short options with a login, by program: -u name:password
	loginOptions = map[string][]string{
		"curl": {"-u", "-U", "--user", "--proxy-user"}, "sshpass": {"-p"}, "mysql": {"-p"}, "mariadb": {"-p"},
		"mysqldump": {"-p"}, "redis-cli": {"-a"}, "docker": {"-p"}, "podman": {"-p"},
	}
)

// CommandLine joins the arguments of a process for people to read, without the
// secrets that can be told from their form. Others may stay in: that cannot be
// known. It is done before the text leaves the helper.
func CommandLine(args []string) string {
	var b strings.Builder
	var logins []string
	hide := false
	for i, a := range args {
		if i == 0 {
			logins = loginOptions[a[strings.LastIndexByte(a, '/')+1:]]
		}
		whole := a
		switch {
		case hide && i > 0:
			a = hidden
		default:
			for _, o := range logins {
				// -uNAME:PASSWORD in one piece. A port mapping is no login, but losing it does no harm.
				if i > 0 && len(o) == 2 && len(a) > 2 && strings.HasPrefix(a, o) {
					a = o + hidden
				} else if i > 0 && len(o) > 2 && strings.HasPrefix(a, o+"=") {
					a = o + "=" + hidden
				}
			}
			a = secretHeader.ReplaceAllString(a, "${1}"+hidden)
			a = secretScheme.ReplaceAllString(a, "${1}"+hidden)
			a = secretLogin.ReplaceAllString(a, "${1}"+hidden)
			a = secretInURL.ReplaceAllString(a, "${1}"+hidden+"@")
			a = secretItself.ReplaceAllString(a, hidden)
			a = secretValue.ReplaceAllString(a, "${1}"+hidden)
		}
		hide = !hide && i > 0 && (secretOption.MatchString(whole) || slices.Contains(logins, whole))
		if i > 0 {
			b.WriteByte(' ')
		}
		if a == "" || strings.ContainsAny(a, " \t\n\"'\\") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		b.WriteString(a)
	}
	// Nothing that could move the cursor or turn text around where it is shown.
	text := strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case r < ' ' || r >= 0x7f && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069:
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(b.String(), "\uFFFD"))
	if len(text) > maxCommand {
		cut := maxCommand
		for !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}

var containerID = regexp.MustCompile(`(?:^|[/:-])([0-9a-f]{64})(?:\.scope)?(?:/|$)`)

// ContainerOf finds the ID of a container in the path of a control group, as
// Docker, containerd and k3s write it.
func ContainerOf(cgroup string) string {
	all := containerID.FindAllStringSubmatch(cgroup, -1)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1][1] // the innermost
}
