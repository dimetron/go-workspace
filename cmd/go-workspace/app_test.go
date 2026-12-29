package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go-workspace/internal/control"
)

func TestAppCommand(t *testing.T) {
	const w = "main"
	for _, c := range []struct {
		args, calls, answer string
		code                int
		out                 string
	}{
		{args: "ws list", calls: "workspaces{}", out: "main  Main  running"},
		{args: "sandbox list --json", calls: "workspaces{}", out: `"state": "running"`},
		{args: "workspace create new", calls: `create{"name":"new"}`, out: "made"},
		{args: "workspace create new --project p --branch b --from dev", calls: `create{"name":"new"} start{"workspace":"made"} open{"workspace":"made","project":"p","branch":"b","base":"dev"}`, out: "b is in /projects/p--b of made"},
		{args: "workspace create new --branch b", code: 2},
		{args: "workspace remove main", code: 1, out: "Add --yes"},
		{args: "workspace remove main", answer: "n\n", code: 1, out: "nothing was changed"},
		{args: "workspace remove main", answer: "y\n", calls: `remove{"workspace":"main"}`},
		{args: "workspace remove --yes main", calls: `remove{"workspace":"main"}`},
		{args: "workspace remove main --yes", calls: `remove{"workspace":"main"}`},
		{args: "workspace remove", code: 2, out: "name is missing"},
		{args: "workspace exec main -p kagent -- ls --yes -p", calls: `place{"workspace":"main","project":"kagent"} exec`, code: 7, out: `-S /s -i -w /d -e HOME=/root -- /bin/sh -lc exec "$@" sh ls --yes -p`},
		{args: "workspace exec main ls -l", calls: `place{"workspace":"main"} exec`, code: 7, out: "sh ls -l"},
		{args: "workspace exec main", code: 2},
		{args: "project list --in main", calls: `checkouts{"workspace":"main"}`, out: "bad?name"},
		{args: "project add https://example.com/a/b", calls: `add{"project":"https://example.com/a/b"}`, out: "b"},
		{args: "project open b", code: 2, out: "--in"},
		{args: "project remove b --yes", calls: `forget{"project":"b"}`},
		{args: "project remove b --in main --yes", calls: `close{"workspace":"main","project":"b"}`},
		{args: "project remove b", code: 1, out: "Add --yes"},
		{args: "project nonsense b", code: 2},
		{args: "workspace start main --yes", code: 2},
		{args: "project", out: "project sync"},
		{args: "disk", calls: "disk{}", out: "9.0 GB free of 100 GB"},
		{args: "disk main --all", calls: `disk{"workspace":"main"}`, out: "a/b:1"},
		{args: "disk usage", calls: "disk{}", out: "1 smaller"},
		{args: "disk --json", calls: "disk{}", out: `"free": 9000000000`},
		{args: "disk clean", calls: "disk{}", code: 1, out: "Add --yes"},
		{args: "disk clean", calls: "disk{}", answer: "n\n", code: 1, out: "10 GB  Main, Build cache"},
		{args: "disk clean --yes main", calls: `disk{"workspace":"main"} clean{"workspace":"main","name":"build-cache"} disk{"workspace":"main"}`, out: "Freed 0 B"},
		{args: "disk clean a b", code: 2},
		{args: "link create", calls: "link-create{}", out: "go-workspace://pair?code=x"},
		{args: "link create 10.0.0.1 --terminal", calls: `link-create{"name":"10.0.0.1","terminal":true}`, out: "like a password"},
		{args: "link list", calls: "links{}", out: "k1  10.0.0.1  yes       never"},
		{args: "link terminal k1", calls: `link-terminal{"name":"k1","terminal":true}`},
		{args: "link terminal k1 --off", calls: `link-terminal{"name":"k1"}`},
		{args: "link terminal", code: 2, out: "name is missing"},
		{args: "link remove k1", calls: `link-remove{"name":"k1"}`},
		{args: "proxy main", calls: `proxy{"workspace":"main"}`, out: "127.0.0.1:5000"},
		{args: "proxy work:main --off", calls: `proxy{"workspace":"work:main","off":true}`},
		{args: "proxy main db.internal 22", calls: "connect main db.internal:22"},
		{args: "proxy main fd00::1 22", calls: "connect main [fd00::1]:22"},
		{args: "proxy main db.internal", code: 2, out: "a host and a port"},
		{args: "proxy --off", code: 2, out: "name is missing"},
		{args: "proxy", out: "ProxyCommand="},
		{args: "disk --help", out: "disk clean"},
	} {
		var calls []string
		var out strings.Builder
		a := &app{in: bufio.NewReader(strings.NewReader(c.answer)), out: &out, err: &out, asks: c.answer != "",
			call: func(method string, in control.Request, into any) error {
				b, _ := json.Marshal(in)
				calls = append(calls, method+string(b))
				answer := map[string]string{
					"workspaces": `[{"id":"main","name":"Main","state":"running"}]`, "create": `{"id":"made"}`, "place": `{"socket":"/s","dir":"/d"}`,
					"checkouts": `[{"name":"bad\u001bname"}]`, "add": `{"id":"b"}`, "open": `{"name":"p--b","branch":"b"}`,
					"link-create": `{"id":"k1","address":"10.0.0.1","text":"go-workspace://pair?code=x"}`, "links": `[{"id":"k1","address":"10.0.0.1","terminal":true}]`,
					"disk": `{"total":100000000000,"free":9000000000,"all":{"name":"go-workspace","size":20000000000,"parts":[{"name":"Main","size":20000000000,"workspace":"main","parts":[
						{"name":"Build cache","size":10000000000,"clean":"build-cache","workspace":"main"},{"name":"a/b:1","size":100},{"name":"Old","size":1000000000,"clean":"snapshot:1"}]}]}}`,
				}[method]
				if method == "proxy" && !in.Off {
					answer = `{"address":"127.0.0.1:5000"}`
				}
				if into == nil || answer == "" {
					return nil
				}
				return json.Unmarshal([]byte(answer), into)
			},
			connect: func(workspace, address string) error {
				calls = append(calls, "connect "+workspace+" "+address)
				return nil
			},
			exec: func(args []string) int {
				calls = append(calls, "exec")
				fmt.Fprintln(&out, strings.Join(args, " "))
				return 7
			}}
		if code := a.run(strings.Fields(c.args)); code != c.code || strings.Join(calls, " ") != c.calls || !strings.Contains(out.String(), c.out) {
			t.Errorf("%s: %d %q\n%s", c.args, code, calls, out.String())
		}
	}
}

func TestAppNotRunning(t *testing.T) {
	err := control.Call(t.Context(), t.TempDir()+"/none", "workspaces", control.Request{}, nil)
	if !errors.Is(err, control.ErrNotRunning) || !slices.Contains(strings.Fields(err.Error()), "running;") {
		t.Error(err)
	}
}
