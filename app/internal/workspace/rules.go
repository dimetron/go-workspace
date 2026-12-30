package workspace

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"go-workspace/internal/netwatch"
)

// ruleFile is a file with the rules of a workspace, for people and scripts.
type ruleFile struct {
	Workspace string          `json:"workspace"`
	Exported  time.Time       `json:"exported"`
	Deny      bool            `json:"deny"` // what happens without a rule
	Rules     []netwatch.Rule `json:"rules"`
}

// ExportRules asks where to save the rules of a workspace, and returns the path,
// or "" if the user cancels. The window passes the rules, because the workspace
// can be one of another Mac, and the file belongs on this one.
func (w *Workspaces) ExportRules(name string, p netwatch.Policy) (string, error) {
	path, err := w.Save("Export rules", fileName(name)+" rules.json")
	if err != nil || path == "" {
		return "", err
	}
	f := ruleFile{Workspace: name, Exported: time.Now().Truncate(time.Second), Deny: p.Deny, Rules: slices.Clone(p.Rules)}
	if f.Rules == nil {
		f.Rules = []netwatch.Rule{} // [] and not null
	}
	slices.SortFunc(f.Rules, func(a, b netwatch.Rule) int { return cmp.Or(cmp.Compare(a.App, b.App), cmp.Compare(a.Host, b.Host)) })
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", fmt.Errorf("the rules could not be saved: %w", err)
	}
	return path, nil
}

func fileName(name string) string { return strings.NewReplacer("/", "-", ":", "-").Replace(name) }

// SaveEvents asks where to save the text of TrafficEvents, and returns the path,
// or "" if the user cancels. Only the user may read the file, as command lines
// can say more than others should know.
func (w *Workspaces) SaveEvents(name, events string) (string, error) {
	path, err := w.Save("Export connections", fileName(name)+" connections.ndjson")
	if err != nil || path == "" {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err == nil {
		_, err = f.WriteString(events)
		err = errors.Join(f.Chmod(0o600), err, f.Close()) // it may have been there
	}
	if err != nil {
		return "", fmt.Errorf("the connections could not be saved: %w", err)
	}
	return path, nil
}
