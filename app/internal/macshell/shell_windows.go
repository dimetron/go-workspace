package macshell

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

// shell is the newer PowerShell if it is installed, or the one of Windows.
func shell(ctx context.Context) *exec.Cmd {
	for _, name := range []string{"pwsh.exe", "powershell.exe"} {
		if program, err := exec.LookPath(name); err == nil {
			return exec.CommandContext(ctx, program, "-NoLogo")
		}
	}
	return exec.CommandContext(ctx, os.Getenv("ComSpec"))
}

// folderOf has no answer: Windows does not tell the folder of another process,
// and PowerShell does not change its own.
func folderOf(int) (string, error) {
	return "", errors.New("the folder of this terminal is not known")
}
