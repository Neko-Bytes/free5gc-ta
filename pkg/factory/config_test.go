package factory

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v2"
)

// The trustAnchor settings are read from udrcfg.yaml; durations are written as "2s".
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
		DbConnectorType: DbTypeTrustAnchor,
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

func TestConnectorTypes(t *testing.T) {
	// mongodb is refused: its connect was removed, the UDR would fail every request.
	c := validConfiguration()
	c.DbConnectorType = "mongodb"
	if ok, err := c.validate(); ok || err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Errorf("mongodb accepted (ok=%v, err=%v)", ok, err)
	}
	// Both names select the trust anchor, and both need its address.
	for _, typ := range []DbType{DbTypeTrustAnchor, DbTypeTrustAnchorSDK} {
		tc := validConfiguration()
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
	c = validConfiguration()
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
			c := validConfiguration()
			if err := yaml.Unmarshal([]byte("addr: x:9000\n"+tc.yaml), c.TrustAnchor); err != nil {
				t.Fatalf("yaml: %v", err)
			}
			if ok, err := c.validate(); ok != tc.ok {
				t.Errorf("validate = (%v, %v), want ok=%v", ok, err, tc.ok)
			}
		})
	}
}
