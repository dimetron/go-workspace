//go:build !linux

package natwatch

import "net"

func lookupBy(dial dialer) lookuper { return &net.Resolver{PreferGo: true, Dial: dial} }
