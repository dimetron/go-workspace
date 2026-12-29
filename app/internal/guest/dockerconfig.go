package guest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ValidationTimeout is for one command about the configuration.
const ValidationTimeout = 20 * time.Second

// WriteFile writes a file in the guest that only root can read. The content
// goes through a pipe, as other programs can see the arguments of a command.
func (g *Guest) WriteFile(ctx context.Context, p *Process, name, content string) error {
	cmd := g.Command(ctx, p, "sh", "-c", `umask 077; mkdir -p "${1%/*}" && cat >"$1.new" && mv "$1.new" "$1"`, "sh", name)
	cmd.Args = append(cmd.Args[:2], append([]string{"-i"}, cmd.Args[2:]...)...) // exec -i
	cmd.Stdin = strings.NewReader(content)
	stderr := &Tail{Max: 4096}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cannot write %s in the workspace: %s", name, Explain(stderr.String()))
	}
	return nil
}

// ValidateDockerConfig lets dockerd itself check text.
func (g *Guest) ValidateDockerConfig(ctx context.Context, p *Process, text string) error {
	ctx, cancel := context.WithTimeout(ctx, ValidationTimeout)
	defer cancel()
	const file = "/run/daemon-check.json"
	if err := g.WriteFile(ctx, p, file, text+"\n"); err != nil {
		return err
	}
	defer g.Command(context.WithoutCancel(ctx), p, "rm", "-f", file).Run()
	out, err := g.Command(ctx, p, "dockerd", "--validate", "--config-file", file).CombinedOutput()
	if ctx.Err() != nil {
		return errors.New("Docker took too long to check the configuration")
	}
	if err != nil {
		why := strings.TrimSpace(string(out))
		if i := strings.LastIndexByte(why, '\n'); i >= 0 {
			why = why[i+1:]
		}
		_, after, found := strings.Cut(why, file+": ")
		if found {
			why = after
		}
		return fmt.Errorf("Docker does not accept this: %s", why)
	}
	return nil
}
