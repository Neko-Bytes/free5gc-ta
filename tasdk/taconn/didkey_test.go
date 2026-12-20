package taconn

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
)

func TestBase58Vectors(t *testing.T) {
	// Vectors of the base58 draft (draft-msporny-base58) plus edge cases of leading zeros.
	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{"empty", nil, ""},
		{"one zero byte", []byte{0}, "1"},
		{"leading zeros", []byte{0x00, 0x00, 0x28, 0x7f, 0xb4, 0xcd}, "11233QC4"},
		{"hello", []byte("Hello World!"), "2NEpo7TZRRrLZSi2U"},
		{"fox", []byte("The quick brown fox jumps over the lazy dog."),
			"USm3fpXnKG5EUBx2ndxBDMPVciP5hGey2Jh4NDv6gmeo1LkMeiKrLJUUBk6Z"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := base58Encode(tc.in); got != tc.want {
				t.Errorf("encode = %q, want %q", got, tc.want)
			}
			got, err := base58Decode(tc.want)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if !bytes.Equal(got, tc.in) {
				t.Errorf("decode = %x, want %x", got, tc.in)
			}
		})
	}
}

func TestDIDKeyKnownVector(t *testing.T) {
	// Public key of RFC 8032 test 1. The DID was checked once against the TA's own
	// encoder (an OpenSSL certificate whose did:key the TA's Rust tests assert).
	pub, _ := hex.DecodeString("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")
	const want = "did:key:z6MktwupdmLXVVqTzCw4i46r4uGyosGXRnR3XjN4Zq7oMMsw"
	if got := DIDKey(pub); got != want {
		t.Fatalf("DIDKey = %q, want %q", got, want)
	}
	back, err := ed25519FromDIDKey(want)
	if err != nil {
		t.Fatalf("ed25519FromDIDKey: %v", err)
	}
	if !bytes.Equal(back, pub) {
		t.Errorf("round trip = %x, want %x", back, pub)
	}
}

func TestED25519FromDIDKeyRejects(t *testing.T) {
	// 0x12 0x00 = a multicodec that is not Ed25519, followed by 32 bytes.
	notEd := didKeyPrefix + base58Encode(append([]byte{0x12, 0x00}, make([]byte, 32)...))
	short := didKeyPrefix + base58Encode(append([]byte{0xed, 0x01}, make([]byte, 31)...))
	tests := []struct {
		name string
		did  string
	}{
		{"empty", ""},
		{"did:web", "did:web:core.example"},
		{"no multibase z", "did:key:6MktwupdmLXVVqTzCw4i46r4uGyosGXRnR3XjN4Zq7oMMsw"},
		{"bad base58 char", "did:key:z6Mk0OIl"},
		{"not ed25519", notEd},
		{"short key", short},
		{"too long", didKeyPrefix + strings.Repeat("z", 200)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if k, err := ed25519FromDIDKey(tc.did); err == nil {
				t.Errorf("accepted %q as key %x", tc.did, k)
			}
		})
	}
}

func TestDIDKeyRoundTripRandom(t *testing.T) {
	for range 20 {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		back, err := ed25519FromDIDKey(DIDKey(pub))
		if err != nil || !bytes.Equal(back, pub) {
			t.Fatalf("round trip of %x: %x, %v", pub, back, err)
		}
	}
}
