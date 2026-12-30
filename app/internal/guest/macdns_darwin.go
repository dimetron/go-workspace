package guest

import (
	"sync"

	"github.com/ebitengine/purego"
)

// dnsEvent is what macOS posts, see notify(3), each time the output of scutil --dns
// changes: dns_configuration_notify_key() in libSystem has this name.
const dnsEvent = "com.apple.system.SystemConfiguration.dns_configuration"

var dnsCheck = sync.OnceValue(func() func() bool { return notifyCheck(dnsEvent) })

// notifyCheck returns a function that reports whether an event was posted since its
// last call. It reads a word of shared memory. It is nil if macOS does not offer it.
func notifyCheck(event string) func() bool {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
	if err != nil {
		return nil
	}
	var register func(name string, token *int32) uint32
	var check func(token int32, changed *int32) uint32
	purego.RegisterLibFunc(&register, lib, "notify_register_check")
	purego.RegisterLibFunc(&check, lib, "notify_check")
	var token int32
	if register(event, &token) != 0 {
		return nil
	}
	return func() bool {
		var changed int32
		return check(token, &changed) != 0 || changed != 0
	}
}

// dnsChanged reports whether the Mac's DNS servers changed since the last call, and
// whether macOS tells of changes at all.
func dnsChanged() (changed, told bool) {
	check := dnsCheck()
	return check != nil && check(), check != nil
}
