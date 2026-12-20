package factory

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// testIdentity writes a fresh Ed25519 key and returns PCF's mTLS settings for it.
func testIdentity(t *testing.T) taconn.MTLSConfig {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "pcf.pem")
	if err = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return taconn.MTLSConfig{KeyFile: path, DID: "did:web:dids.core.tandem.lab", TADID: taconn.DIDKey(pub)}
}

func TestTrustAnchorConfig(t *testing.T) {
	id := testIdentity(t)
	noKey := id
	noKey.KeyFile = ""
	tests := map[string]struct {
		ta      *TrustAnchorConfig
		wantErr string // "" = valid
	}{
		"missing section":   {nil, "trustAnchor.addr is required"},
		"empty addr":        {&TrustAnchorConfig{}, "trustAnchor.addr is required"},
		"addr and identity": {&TrustAnchorConfig{Addr: "trust-anchor:9443", MTLSConfig: id}, ""},
		"no key file":       {&TrustAnchorConfig{Addr: "trust-anchor:9443", MTLSConfig: noKey}, "keyFile"},
		"with units": {
			&TrustAnchorConfig{
				Addr: "a:1", MTLSConfig: id,
				CallTimeout: 2 * time.Second, PhonebookCacheTTL: 30 * time.Second,
			}, "",
		},
		"callTimeout without unit": {&TrustAnchorConfig{Addr: "a:1", MTLSConfig: id, CallTimeout: 2}, "with a unit"},
		"cache ttl without unit":   {&TrustAnchorConfig{Addr: "a:1", MTLSConfig: id, PhonebookCacheTTL: 30}, "with a unit"},
		"negative callTimeout":     {&TrustAnchorConfig{Addr: "a:1", MTLSConfig: id, CallTimeout: -time.Second}, "negative"},
		"cache off (negative ttl)": {&TrustAnchorConfig{Addr: "a:1", MTLSConfig: id, PhonebookCacheTTL: -1}, ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := tc.ta.validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("valid config refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("validate = %v, want an error with %q", err, tc.wantErr)
			}
		})
	}
}
