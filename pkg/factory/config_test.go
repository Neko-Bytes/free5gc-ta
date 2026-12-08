package factory

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v2"
)

// The trust-anchor-sdk settings are read from udrcfg.yaml; durations are written as "2s".
func TestTrustAnchorConfigYAML(t *testing.T) {
	src := `
addr: trust-anchor:9000
ownerId: 1
callTimeout: 2s
phonebookCacheTtl: 30s
`
	var tc TrustAnchorConfig
	if err := yaml.Unmarshal([]byte(src), &tc); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	if tc.Addr != "trust-anchor:9000" || tc.OwnerID != 1 ||
		tc.CallTimeout != 2*time.Second || tc.PhonebookCacheTTL != 30*time.Second {
		t.Errorf("parsed %+v", tc)
	}
}

func validConfiguration() *Configuration {
	return &Configuration{
		Sbi:             &Sbi{Scheme: "http", RegisterIPv4: "127.0.0.4", BindingIPv4: "127.0.0.4", Port: 8000},
		DbConnectorType: "trust-anchor-sdk",
		TrustAnchor:     &TrustAnchorConfig{Addr: "127.0.0.1:9000"},
		NrfUri:          "http://127.0.0.10:8000",
	}
}

func TestTrustAnchorSDKNeedsAddr(t *testing.T) {
	c := validConfiguration()
	if ok, err := c.validate(); !ok || err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	c = validConfiguration()
	c.TrustAnchor = nil
	if ok, err := c.validate(); ok || err == nil || !strings.Contains(err.Error(), "trustAnchor.addr") {
		t.Errorf("missing trustAnchor accepted (ok=%v, err=%v)", ok, err)
	}

	c = validConfiguration()
	c.TrustAnchor.Addr = ""
	if ok, err := c.validate(); ok || err == nil {
		t.Errorf("empty addr accepted (ok=%v, err=%v)", ok, err)
	}

	c = validConfiguration()
	c.TrustAnchor.CallTimeout = -time.Second
	if ok, err := c.validate(); ok || err == nil {
		t.Errorf("negative callTimeout accepted (ok=%v, err=%v)", ok, err)
	}
}

func TestOldConnectorTypesStillValid(t *testing.T) {
	for _, typ := range []DbType{"mongodb", "trust-anchor"} {
		c := validConfiguration()
		c.DbConnectorType = typ
		c.TrustAnchor = nil
		if ok, err := c.validate(); !ok || err != nil {
			t.Errorf("%s rejected: %v", typ, err)
		}
	}
	c := validConfiguration()
	c.DbConnectorType = "postgres"
	if ok, _ := c.validate(); ok {
		t.Errorf("unknown dbConnectorType accepted")
	}
}
