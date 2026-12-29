package netwatch

import (
	"bytes"
	"encoding/binary"
	"net"
	"strings"
)

// maxHello is the most that is read to find a host name.
const maxHello = 16<<10 + 5

// HostOf finds the host name that a client asks for in the first bytes that it
// sends: the server name of a TLS handshake or the Host line of an HTTP
// request. more says that the bytes are the start of a longer handshake.
func HostOf(b []byte) (name string, more bool) {
	const handshake = 22
	if len(b) > 0 && b[0] == handshake {
		if len(b) < 5 {
			return "", true
		}
		if n := 5 + int(binary.BigEndian.Uint16(b[3:])); len(b) < n && n <= maxHello {
			return "", true
		}
		return clean(serverName(b[5:])), false
	}
	line, rest, ok := bytes.Cut(b, []byte("\r\n"))
	if !ok || !bytes.Contains(line, []byte(" HTTP/1.")) {
		return "", false
	}
	for len(rest) > 0 {
		line, rest, _ = bytes.Cut(rest, []byte("\r\n"))
		if k, v, ok := bytes.Cut(line, []byte(":")); ok && strings.EqualFold(string(k), "host") {
			host := strings.TrimSpace(string(v))
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			return clean(host), false
		}
	}
	return "", false
}

func clean(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !validName(host) || net.ParseIP(host) != nil {
		return ""
	}
	return host
}

// serverName reads the server_name extension of a ClientHello.
func serverName(b []byte) string {
	// take cuts a block with a length of size bytes in front of it.
	take := func(b []byte, size int) (block, rest []byte) {
		if len(b) < size {
			return nil, nil
		}
		n := 0
		for _, c := range b[:size] {
			n = n<<8 | int(c)
		}
		if b = b[size:]; n > len(b) {
			return b, nil // the rest is in another record
		}
		return b[:n], b[n:]
	}
	const clientHello, versionAndRandom = 1, 34
	if len(b) < 1 || b[0] != clientHello {
		return ""
	}
	hello, _ := take(b[1:], 3)
	if len(hello) < versionAndRandom {
		return ""
	}
	_, hello = take(hello[versionAndRandom:], 1) // session
	_, hello = take(hello, 2)                    // cipher suites
	_, hello = take(hello, 1)                    // compression
	extensions, _ := take(hello, 2)
	for len(extensions) >= 4 {
		kind := binary.BigEndian.Uint16(extensions)
		var body []byte
		body, extensions = take(extensions[2:], 2)
		if kind != 0 {
			continue
		}
		list, _ := take(body, 2)
		if len(list) < 1 || list[0] != 0 {
			return ""
		}
		name, _ := take(list[1:], 2)
		return string(name)
	}
	return ""
}
