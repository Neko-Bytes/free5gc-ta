package factory

import (
	"strings"
	"testing"
	"time"
)

func TestTrustAnchorConfig(t *testing.T) {
	tests := map[string]struct {
		ta      *TrustAnchorConfig
		wantErr string // "" = valid
	}{
		"missing section": {nil, "trustAnchor.addr is required"},
		"empty addr":      {&TrustAnchorConfig{}, "trustAnchor.addr is required"},
		"addr only":       {&TrustAnchorConfig{Addr: "trust-anchor:9000"}, ""},
		"with units": {
			&TrustAnchorConfig{Addr: "a:1", CallTimeout: 2 * time.Second, PhonebookCacheTTL: 30 * time.Second}, "",
		},
		"callTimeout without unit": {&TrustAnchorConfig{Addr: "a:1", CallTimeout: 2}, "with a unit"},
		"cache ttl without unit":   {&TrustAnchorConfig{Addr: "a:1", PhonebookCacheTTL: 30}, "with a unit"},
		"negative callTimeout":     {&TrustAnchorConfig{Addr: "a:1", CallTimeout: -time.Second}, "negative"},
		"cache off (negative ttl)": {&TrustAnchorConfig{Addr: "a:1", PhonebookCacheTTL: -1}, ""},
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
