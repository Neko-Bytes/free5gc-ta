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
	"gopkg.in/yaml.v2"
)

// testIdentity writes a fresh Ed25519 key and returns UDR's mTLS settings for it.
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
	path := filepath.Join(t.TempDir(), "udr.pem")
	if err = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	_, taKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return taconn.MTLSConfig{
		KeyFile: path,
		DID:     "did:web:dids.core.tandem.lab",
		TADID:   taconn.DIDKey(taKey.Public().(ed25519.PublicKey)),
	}
}

// The trustAnchor settings are read from udrcfg.yaml; durations are written as "2s".
func TestTrustAnchorConfigYAML(t *testing.T) {
	src := `
addr: trust-anchor:9443
keyFile: /keys/udr.pem
did: did:web:dids.core.tandem.lab
taDid: did:key:z6Mk
callTimeout: 2s
phonebookCacheTtl: 30s
`
	var tc TrustAnchorConfig
	if err := yaml.Unmarshal([]byte(src), &tc); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	if tc.Addr != "trust-anchor:9443" || tc.KeyFile != "/keys/udr.pem" ||
		tc.DID != "did:web:dids.core.tandem.lab" || tc.TADID != "did:key:z6Mk" ||
		tc.CallTimeout != 2*time.Second || tc.PhonebookCacheTTL != 30*time.Second {
		t.Errorf("parsed %+v", tc)
	}
}

func validConfiguration(t *testing.T) *Configuration {
	t.Helper()
	return &Configuration{
		Sbi:             &Sbi{Scheme: "http", RegisterIPv4: "127.0.0.4", BindingIPv4: "127.0.0.4", Port: 8000},
		DbConnectorType: DbTypeTrustAnchor,
		TrustAnchor:     &TrustAnchorConfig{Addr: "127.0.0.1:9446", MTLSConfig: testIdentity(t)},
		NrfUri:          "http://127.0.0.10:8000",
	}
}

func TestTrustAnchorSDKNeedsAddr(t *testing.T) {
	c := validConfiguration(t)
	if ok, err := c.validate(); !ok || err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	c = validConfiguration(t)
	c.TrustAnchor = nil
	if ok, err := c.validate(); ok || err == nil || !strings.Contains(err.Error(), "trustAnchor.addr") {
		t.Errorf("missing trustAnchor accepted (ok=%v, err=%v)", ok, err)
	}

	c = validConfiguration(t)
	c.TrustAnchor.Addr = ""
	if ok, err := c.validate(); ok || err == nil {
		t.Errorf("empty addr accepted (ok=%v, err=%v)", ok, err)
	}

	c = validConfiguration(t)
	c.TrustAnchor.KeyFile = filepath.Join(t.TempDir(), "missing.pem")
	if ok, err := c.validate(); ok || err == nil || !strings.Contains(err.Error(), "key file") {
		t.Errorf("missing key file accepted (ok=%v, err=%v)", ok, err)
	}

	c = validConfiguration(t)
	c.TrustAnchor.CallTimeout = -time.Second
	if ok, err := c.validate(); ok || err == nil {
		t.Errorf("negative callTimeout accepted (ok=%v, err=%v)", ok, err)
	}
}

func TestConnectorTypes(t *testing.T) {
	// mongodb is refused: its connect was removed, the UDR would fail every request.
	c := validConfiguration(t)
	c.DbConnectorType = "mongodb"
	if ok, err := c.validate(); ok || err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Errorf("mongodb accepted (ok=%v, err=%v)", ok, err)
	}
	// Both names select the trust anchor, and both need its address.
	for _, typ := range []DbType{DbTypeTrustAnchor, DbTypeTrustAnchorSDK} {
		tc := validConfiguration(t)
		tc.DbConnectorType = typ
		if !tc.UsesTrustAnchor() {
			t.Errorf("%s: UsesTrustAnchor = false", typ)
		}
		if ok, err := tc.validate(); !ok || err != nil {
			t.Errorf("%s rejected: %v", typ, err)
		}
		tc.TrustAnchor = nil
		if ok, err := tc.validate(); ok || err == nil {
			t.Errorf("%s without trustAnchor.addr accepted", typ)
		}
	}
	c = validConfiguration(t)
	c.DbConnectorType = "postgres"
	if ok, err := c.validate(); ok || err == nil {
		t.Errorf("unknown dbConnectorType accepted")
	}
}

// A duration without a unit is read as nanoseconds; such values are refused.
func TestDurationsNeedAUnit(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml string
		ok   bool
	}{
		"callTimeout 2s":         {"callTimeout: 2s", true},
		"callTimeout 2":          {"callTimeout: 2", false},
		"callTimeout 0 default":  {"callTimeout: 0", true},
		"cacheTtl 30s":           {"phonebookCacheTtl: 30s", true},
		"cacheTtl 30":            {"phonebookCacheTtl: 30", false},
		"cacheTtl -1s cache off": {"phonebookCacheTtl: -1s", true},
	} {
		t.Run(name, func(t *testing.T) {
			c := validConfiguration(t)
			if err := yaml.Unmarshal([]byte("addr: x:9000\n"+tc.yaml), c.TrustAnchor); err != nil {
				t.Fatalf("yaml: %v", err)
			}
			if ok, err := c.validate(); ok != tc.ok {
				t.Errorf("validate = (%v, %v), want ok=%v", ok, err, tc.ok)
			}
		})
	}
}
