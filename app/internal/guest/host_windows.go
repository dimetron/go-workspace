package guest

import "path/filepath"

// HostName is what messages call the computer that the app runs on.
const HostName = "this PC"

const noAgentHint = ". Start the service OpenSSH Authentication Agent, or switch on the SSH agent in the settings of 1Password."

// hostFolders are where folders that can be shared are: the drives.
var hostFolders = func() (drives []string) {
	for d := 'a'; d <= 'z'; d++ {
		drives = append(drives, "/"+string(d))
	}
	return drives
}()

const hostFoldersAre = "a drive"

// PublishAddr is where the PC offers the ports that programs in a workspace
// listen on. Only programs of this PC reach them.
var PublishAddr = "127.0.0.1"

// partsNear returns the command line tool and the guest image next to the app.
func partsNear(exe string) (tool, image string) {
	dir := filepath.Dir(exe)
	return filepath.Join(dir, "bin", "go-workspace.exe"), filepath.Join(dir, "linux", "image.tar")
}
