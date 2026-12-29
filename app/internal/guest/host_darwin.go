package guest

import "path/filepath"

// HostName is what messages call the computer that the app runs on.
const HostName = "this Mac"

const noAgentHint = ". In 1Password, switch on Settings, Developer, Use the SSH agent."

// hostFolders are where folders that can be shared are.
var hostFolders = []string{"/Users", "/Volumes"}

const hostFoldersAre = "/Users, /Volumes"

// PublishAddr is where the Mac offers the ports that programs in a workspace
// listen on. 0.0.0.0 is every address: other machines on the LAN and the
// tailnet reach them too, such as an sshd in a container. The k3s API stays on
// the loopback address, since a fixed -p comes first.
var PublishAddr = "0.0.0.0"

// partsNear returns the command line tool and the guest image in the app bundle.
func partsNear(exe string) (tool, image string) {
	contents := filepath.Dir(filepath.Dir(exe))
	return filepath.Join(contents, "Helpers", "go-workspace"), filepath.Join(contents, "Resources", "linux", "image.tar")
}
