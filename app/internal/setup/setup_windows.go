package setup

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const hasChoice = true

var switchedOn atomic.Bool // in this run, so Windows has to restart

func step() string {
	switch {
	case hypervisor():
		return ""
	case noHypervisor(runtime.GOARCH, machine()):
		return "none"
	case switchedOn.Load() || featureOn():
		return "restart"
	}
	return "enable"
}

// hypervisor asks the platform itself. Its library is there without it too.
func hypervisor() bool {
	ask := windows.NewLazySystemDLL("WinHvPlatform.dll").NewProc("WHvGetCapability")
	if ask.Find() != nil {
		return false
	}
	const present = 0
	var is, written uint32
	r, _, _ := ask.Call(present, uintptr(unsafe.Pointer(&is)), unsafe.Sizeof(is), uintptr(unsafe.Pointer(&written)))
	return int32(r) >= 0 && is != 0
}

func machine() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\BIOS`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	maker, _, _ := k.GetStringValue("SystemManufacturer")
	name, _, _ := k.GetStringValue("SystemProductName")
	return maker + " " + name
}

var isMacVM = regexp.MustCompile(`(?i)parallels|vmware|apple|qemu|utm`)

// noHypervisor knows the virtual machines on a Mac with Apple silicon. None of
// them gives Windows a hypervisor of its own.
func noHypervisor(arch, machine string) bool { return arch == "arm64" && isMacVM.MatchString(machine) }

func hidden(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

func system(name string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		dir = `C:\Windows\System32`
	}
	return filepath.Join(dir, name)
}

func powershell(script string) *exec.Cmd {
	return hidden(system(`WindowsPowerShell\v1.0\powershell.exe`), "-NoProfile", "-NonInteractive", "-Command", script)
}

func featureOn() bool {
	out, err := powershell(`(Get-CimInstance Win32_OptionalFeature -Filter "Name='HypervisorPlatform'").InstallState`).Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}

func enable() error {
	const cancelled, needsRestart = 1223, 3010
	script := fmt.Sprintf(`try { $p = Start-Process -FilePath '%s' -ArgumentList '/online /enable-feature /featurename:HypervisorPlatform /all /norestart /quiet' -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ErrorAction Stop; exit $p.ExitCode } catch { exit %d }`, system("Dism.exe"), cancelled)
	err := powershell(script).Run()
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		switch code := ended.ExitCode(); code {
		case needsRestart:
			err = nil
		case cancelled:
			return errors.New("Windows needs the permission of an administrator for this")
		default:
			return fmt.Errorf("Windows could not switch it on (error %d): try Windows Features in the Control Panel", code)
		}
	}
	if err == nil {
		switchedOn.Store(true)
	}
	return err
}

func restart() error { return hidden(system("shutdown.exe"), "/r", "/t", "3").Run() }
