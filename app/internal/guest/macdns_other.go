//go:build !darwin

package guest

func dnsChanged() (changed, told bool) { return false, false }
