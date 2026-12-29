package main

import (
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"go-workspace/app/internal/browser"
	"go-workspace/app/internal/files"
	"go-workspace/app/internal/project"
	"go-workspace/app/internal/proxy"
	"go-workspace/app/internal/remote"
	"go-workspace/app/internal/setup"
	"go-workspace/app/internal/workspace"
)

// TestPageCalls compares the calls in the page with the methods of the
// services. Wails refuses a call with another number of arguments, and the page
// skips some errors, so such a mistake shows only as something missing.
func TestPageCalls(t *testing.T) {
	services := map[string]reflect.Type{
		"call": reflect.TypeFor[*workspace.Workspaces](), "on": reflect.TypeFor[*workspace.Workspaces](),
		"project": reflect.TypeFor[*project.Projects](), "board": reflect.TypeFor[*project.Board](),
		"browser": reflect.TypeFor[*browser.Browser](), "remotes": reflect.TypeFor[*remote.Remotes](), "links": reflect.TypeFor[*remote.Links](),
		"proxies": reflect.TypeFor[*proxy.Proxies](), "mac": reflect.TypeFor[*files.Mac](), "setup": reflect.TypeFor[*setup.Setup](),
	}
	start := regexp.MustCompile(`(?:^|[^\w.$])(call|on|project|board|browser|remotes|links|proxies|mac|setup)\(`)
	name := regexp.MustCompile(`^"([A-Z]\w*)"$`)
	files, _ := fs.Glob(frontend, "frontend/*.js")
	found := 0
	for _, file := range files {
		b, err := frontend.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range start.FindAllSubmatchIndex(b, -1) {
			service := string(b[at[2]:at[3]])
			args := arguments(string(b[at[1]:]))
			if (service == "on" || service == "mac") && len(args) > 0 {
				args = args[1:] // the Mac
			}
			if len(args) == 0 {
				continue
			}
			n := name.FindStringSubmatch(args[0])
			if n == nil || strings.Contains(strings.Join(args, " "), "...") {
				continue
			}
			found++
			where := path.Base(file) + ": " + service + "(" + strings.Join(args, ", ") + ")"
			m, ok := services[service].MethodByName(n[1])
			if !ok {
				t.Errorf("%s: no such method", where)
				continue
			}
			want := m.Type.NumIn() - 1
			if want > 0 && m.Type.In(1).String() == "context.Context" {
				want--
			}
			if got := len(args) - 1; got != want {
				t.Errorf("%s: %d arguments, the method takes %d", where, got, want)
			}
		}
	}
	if found < 50 {
		t.Errorf("only %d calls found", found)
	}
	// The part that passes the calls on must not add an argument either.
	if b, _ := frontend.ReadFile("frontend/services.js"); !strings.Contains(string(b), "if (!all.length) return service(name)(method);") {
		t.Error("services.js: a call without arguments must stay one")
	}
}

// arguments splits the arguments of a call, up to its closing parenthesis.
func arguments(s string) (out []string) {
	depth, from := 0, 0
	var quote rune
	add := func(to int) {
		if a := strings.TrimSpace(s[from:to]); a != "" {
			out = append(out, a)
		}
		from = to + 1
	}
	escaped := false
	for i, c := range s {
		switch {
		case escaped:
			escaped = false
		case quote != 0:
			escaped = c == '\\'
			if c == quote {
				quote = 0
			}
		case strings.ContainsRune("\"'`", c):
			quote = c
		case strings.ContainsRune("([{", c):
			depth++
		case strings.ContainsRune(")]}", c):
			if depth == 0 {
				add(i)
				return out
			}
			depth--
		case c == ',' && depth == 0:
			add(i)
		}
	}
	return out
}
