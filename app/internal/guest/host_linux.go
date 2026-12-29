package guest

import "path/filepath"

// HostName is what messages call the computer that the server runs on.
const HostName = "this server"

const noAgentHint = "."

// hostFolders are where folders that can be shared are.
var hostFolders = []string{"/home", "/srv", "/mnt", "/media"}

const hostFoldersAre = "/home, /srv, /mnt, /media"

// PublishAddr is where the server offers the ports that programs in a workspace
// listen on. It may be on the internet, so nobody else reaches them unless the
// one who starts it says so.
var PublishAddr = "127.0.0.1"

// partsNear returns the command line tool and the guest image that were
// installed with the server.
func partsNear(exe string) (tool, image string) {
	dir := filepath.Dir(exe)
	return filepath.Join(dir, "go-workspace"), filepath.Join(dir, "linux", "image.tar")
}
