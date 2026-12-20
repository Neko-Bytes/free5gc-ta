package taconn

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// did:key of an Ed25519 key (trust-anchor/docs/mtls-clients.md, "Identity"):
//
//	did:key:z<base58btc(0xed 0x01 || 32-byte public key)>
const didKeyPrefix = "did:key:z"

// ed25519Multicodec is the multicodec prefix of an Ed25519 public key.
var ed25519Multicodec = []byte{0xed, 0x01}

// maxDIDKeyLen bounds the input before base58 decoding (34 bytes encode to at most 47
// characters), so a hostile config value cannot make the big-number loop expensive.
const maxDIDKeyLen = len(didKeyPrefix) + 64

// DIDKey returns the did:key of an Ed25519 public key ("did:key:z6Mk...").
// The TA binds this DID to an owner on add_owner; operators need it for the TA's
// `admin-did` setting.
func DIDKey(pub ed25519.PublicKey) string {
	return didKeyPrefix + base58Encode(append(slices.Clone(ed25519Multicodec), pub...))
}

// PublicKeyMultibase returns the key as a DID document's publicKeyMultibase ("z6Mk..."):
// the did:key without its "did:key:" prefix.
func PublicKeyMultibase(pub ed25519.PublicKey) string {
	return strings.TrimPrefix(DIDKey(pub), "did:key:")
}

// ed25519FromDIDKey returns the Ed25519 public key encoded in a did:key.
func ed25519FromDIDKey(did string) (ed25519.PublicKey, error) {
	enc, ok := strings.CutPrefix(did, didKeyPrefix)
	if !ok || len(did) > maxDIDKeyLen {
		return nil, fmt.Errorf("%q is not a base58btc did:key", did)
	}
	raw, err := base58Decode(enc)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", did, err)
	}
	key, ok := bytes.CutPrefix(raw, ed25519Multicodec)
	if !ok || len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%q is not the did:key of an Ed25519 key", did)
	}
	return ed25519.PublicKey(key), nil
}

// Bitcoin alphabet, as base58btc in multibase uses it. Go's standard library has no
// base58, and a dependency for these few lines is not worth it.
const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var big58 = big.NewInt(58)

func base58Encode(in []byte) string {
	n := new(big.Int).SetBytes(in)
	mod := new(big.Int)
	var out []byte
	for n.Sign() > 0 {
		n.DivMod(n, big58, mod)
		out = append(out, b58Alphabet[mod.Int64()])
	}
	// Each leading zero byte is one leading '1' (the number itself loses them).
	for _, b := range in {
		if b != 0 {
			break
		}
		out = append(out, b58Alphabet[0])
	}
	slices.Reverse(out)
	return string(out)
}

func base58Decode(s string) ([]byte, error) {
	n := new(big.Int)
	for i := range len(s) {
		d := strings.IndexByte(b58Alphabet, s[i])
		if d < 0 {
			return nil, fmt.Errorf("invalid base58 character %q", s[i])
		}
		n.Mul(n, big58).Add(n, big.NewInt(int64(d)))
	}
	zeros := 0
	for zeros < len(s) && s[zeros] == b58Alphabet[0] {
		zeros++
	}
	return append(make([]byte, zeros), n.Bytes()...), nil
}
