package factory

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"gopkg.in/yaml.v2"
)

// taSection returns a trustAnchor section with a fresh key file and the given extra fields.
func taSection(t *testing.T, extra string) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "webconsole.pem")
	if err = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// The enrollment key is just another Ed25519 key; the same file serves the test.
	return fmt.Sprintf("trustAnchor: {addr: trust-anchor:9443, keyFile: %[1]s, enrollmentKeyFile: %[1]s, "+
		"did: did:web:dids.core.tandem.lab, taDid: %[2]s, didService: http://did-service:8080%[3]s}\n",
		path, taconn.DIDKey(pub), extra)
}

const baseConfig = `
nrfUri: http://127.0.0.10:8000
mongodb:
  name: free5gc
  url: mongodb://db:27017
billingServer:
  enable: true
  hostIPv4: 127.0.0.1
  listenPort: 2121
  portRange: {start: 2123, end: 2130}
  basePath: /tmp/webconsole
`

func TestValidate(t *testing.T) {
	tests := map[string]struct {
		ta      string // extra fields of the trustAnchor section, e.g. ", callTimeout: 2s"
		noTA    bool   // leave the trustAnchor section out
		drop    string // a line of baseConfig to remove
		wantErr string // "" = valid
	}{
		"base":                      {},
		"callTimeout 2s":            {ta: ", callTimeout: 2s"},
		"callTimeout without unit":  {ta: ", callTimeout: 2", wantErr: "with a unit"},
		"negative callTimeout":      {ta: ", callTimeout: -1s", wantErr: "negative"},
		"no trustAnchor":            {noTA: true, wantErr: "trustAnchor.addr is required"},
		"no key file":               {ta: ", keyFile: ''", wantErr: "keyFile"},
		"no DID service":            {ta: ", didService: ''", wantErr: "didService"},
		"no enrollment key":         {ta: ", enrollmentKeyFile: /nope.pem", wantErr: "enrollmentKeyFile"},
		"mongodb missing (crashed)": {drop: "mongodb:", wantErr: "ongodb"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := baseConfig
			if tc.drop != "" {
				cfg = strings.Replace(cfg, "mongodb:\n  name: free5gc\n  url: mongodb://db:27017\n", "", 1)
			}
			var c Configuration
			if !tc.noTA {
				cfg += taSection(t, tc.ta)
			}
			if err := yaml.Unmarshal([]byte(cfg), &c); err != nil {
				t.Fatalf("yaml: %v", err)
			}
			ok, err := c.validate()
			if tc.wantErr == "" {
				if !ok || err != nil {
					t.Fatalf("valid config refused: %v", err)
				}
				return
			}
			if ok || err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("validate = (%v, %v), want an error with %q", ok, err, tc.wantErr)
			}
		})
	}
}
