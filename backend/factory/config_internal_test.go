package factory

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v2"
)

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
		extra   string
		drop    string // a line of baseConfig to remove
		wantErr string // "" = valid
	}{
		"base":                      {},
		"trustAnchor 2s":            {extra: "trustAnchor: {addr: trust-anchor:9000, callTimeout: 2s}\n"},
		"callTimeout without unit":  {extra: "trustAnchor: {callTimeout: 2}\n", wantErr: "with a unit"},
		"negative callTimeout":      {extra: "trustAnchor: {callTimeout: -1s}\n", wantErr: "negative"},
		"mongodb missing (crashed)": {drop: "mongodb:", wantErr: "ongodb"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := baseConfig
			if tc.drop != "" {
				cfg = strings.Replace(cfg, "mongodb:\n  name: free5gc\n  url: mongodb://db:27017\n", "", 1)
			}
			var c Configuration
			if err := yaml.Unmarshal([]byte(cfg+tc.extra), &c); err != nil {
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
