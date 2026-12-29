package keychain

// A server has no keychain that is open without somebody who logs in. So the
// file is as it is, and only its user can read it.
func seal(b []byte) ([]byte, error) { return b, nil }
func open(b []byte) ([]byte, error) { return b, nil }
