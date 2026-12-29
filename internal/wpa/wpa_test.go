package wpa

import (
	"bytes"
	"crypto/aes"
	"encoding/hex"
	"testing"
)

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func expect(t *testing.T, what string, got []byte, want string) {
	t.Helper()
	if hex.EncodeToString(got) != want {
		t.Errorf("%s:\n got %x\nwant %s", what, got, want)
	}
}

// Vectors from IEEE 802.11 annex J.
func TestStandardVectors(t *testing.T) {
	key, err := MasterKey("password", []byte("IEEE"))
	if err != nil {
		t.Fatal(err)
	}
	expect(t, "master key", key, "f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e")
	expect(t, "PRF", prf(bytes.Repeat([]byte{0x0b}, 20), "prefix", []byte("Hi There"), 64),
		"bcd4c650b30b9684951829e0d75f9d54b862175ed9f00606e17d8da35402ffee75df78c3d31e0f889f012120c0862beb67753e7439ae242edb8373698356cf5a")

	block, _ := aes.NewCipher(unhex("c97c1f67ce371185514a8a19f2bdd52f"))
	c := ccm{block}
	header := unhex("0848c32c0fd2e128a57c5030f1844408abaea5b8fcba8033")
	plain := unhex("f8ba1a55d02f85ae967bb62fb6cda8eb7e78a050")
	sealed := c.seal(header, plain, 0xb5039776e70c, 0)
	expect(t, "CCMP", sealed, "0ce700207697"+"03b5"+"f3d0a2fe9a3dbf2342a643e43246e80c3c04d019"+"7845ce0b16f97623")
	pn, _, _ := split(sealed)
	if out, err := c.open(header, sealed, pn); err != nil || !bytes.Equal(out, plain) {
		t.Errorf("open: %x %v", out, err)
	}
	for _, i := range []int{8, len(sealed) - 1} {
		bad := bytes.Clone(sealed)
		bad[i] ^= 1
		if _, err := c.open(header, bad, pn); err == nil {
			t.Errorf("accepted a frame with byte %d changed", i)
		}
	}
}

// RFC 3394 section 4.1.
func TestUnwrap(t *testing.T) {
	kek, in := unhex("000102030405060708090a0b0c0d0e0f"), unhex("1fa68b0a8112b447aef34bd8fb5a7b829d3e862371d2cfe5")
	out, err := unwrap(kek, in)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, "unwrap", out, "00112233445566778899aabbccddeeff")
	in[9] ^= 1
	if _, err := unwrap(kek, in); err == nil {
		t.Error("accepted changed key data")
	}
}

func TestPassphraseLength(t *testing.T) {
	for _, p := range []string{"", "1234567", string(make([]byte, 64))} {
		if _, err := MasterKey(p, []byte("x")); err == nil {
			t.Errorf("%d characters accepted", len(p))
		}
	}
}

func FuzzHandle(f *testing.F) {
	f.Add([]byte{2, 3, 0, 95, 2, 0, 0x8a})
	f.Fuzz(func(t *testing.T, b []byte) {
		s := New(make([]byte, 32), [6]byte{1}, [6]byte{2}, Element)
		s.Handle(b)
		s.Open(make([]byte, 24), b)
	})
}
