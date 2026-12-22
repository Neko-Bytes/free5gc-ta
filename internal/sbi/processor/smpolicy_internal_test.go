package processor

import (
	"testing"

	"github.com/free5gc/openapi/models"
)

// A zero or missing field in the provisioned lists made the SM policy handler panic, so the
// UE got no PDU session.
func TestProvisionedDocsWithMissingFields(t *testing.T) {
	if got := numberIn(map[string]interface{}{"precedence": float64(128)}, "precedence"); got != 128 {
		t.Errorf("precedence = %d, want 128", got)
	}
	if got := numberIn(map[string]interface{}{}, "precedence"); got != 0 {
		t.Errorf("missing precedence = %d, want 0", got)
	}
	if q := newQosDataWithQosFlowMap(map[string]interface{}{"5qi": float64(9)}); q.QosId != "0" || q.Var5qi != 9 {
		t.Errorf("QoS flow without qosRef = %+v, want QosId 0 and 5QI 9", q)
	}
}

func TestSetChargingMethod(t *testing.T) {
	tests := map[string]struct {
		doc             map[string]interface{}
		online, offline bool
	}{
		"online":  {map[string]interface{}{"chargingMethod": "Online"}, true, false},
		"offline": {map[string]interface{}{"chargingMethod": "Offline"}, false, true},
		"missing": {map[string]interface{}{}, false, false},
		"nil":     {nil, false, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var d models.ChargingData
			setChargingMethod(&d, tc.doc)
			if d.Online != tc.online || d.Offline != tc.offline {
				t.Errorf("online %v offline %v, want %v %v", d.Online, d.Offline, tc.online, tc.offline)
			}
		})
	}
}
