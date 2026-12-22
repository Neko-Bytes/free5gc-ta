package processor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/policydata"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	"github.com/gin-gonic/gin"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/openapi/udr/DataRepository"
	pcf_context "github.com/free5gc/pcf/internal/context"
	"github.com/free5gc/pcf/internal/tadata"
	"github.com/free5gc/pcf/internal/util"
)

const testSupi = "imsi-208930000000001"

// contextOnly is a PCF of which the handler may use only the context.
type contextOnly struct {
	PCF
	ctx *pcf_context.PCFContext
}

func (c contextOnly) Context() *pcf_context.PCFContext { return c.ctx }

// useTestTA gives PCF an in-memory TA with one subscriber: two flow rules, the second one
// with flow-level charging, and slice-level charging.
func useTestTA(t *testing.T) *tastore.MemBackend {
	t.Helper()
	ctx := context.Background()
	mem := tastore.NewMemBackend()
	store := tastore.New(mem)
	dir := directory.New(store, 1, directory.Options{CacheTTL: -1})
	if err := dir.Register(ctx, testSupi, directory.Entry{OwnerID: 7}); err != nil {
		t.Fatal(err)
	}
	for kind, list := range map[policydata.Kind]string{
		policydata.FlowRules: `[{"filter":"1.1.1.1/32","snssai":"01010203","dnn":"internet"},
			{"filter":"2.2.2.2/32","snssai":"01010203","dnn":"internet"}]`,
		policydata.Charging: `[{"chargingMethod":"Offline","snssai":"01010203","dnn":"","filter":""},
			{"chargingMethod":"Online","snssai":"01010203","dnn":"internet","filter":"2.2.2.2/32"}]`,
	} {
		res, err := schema.Lookup(string(kind))
		if err != nil {
			t.Fatal(err)
		}
		name, err := res.Key(schema.Params{"servingPlmnId": "20893"})
		if err != nil {
			t.Fatal(err)
		}
		key := tastore.Key{Owner: 7, Category: res.Category, Name: name}
		if _, err = store.Put(ctx, key, res.Type, []byte(list)); err != nil {
			t.Fatal(err)
		}
	}
	tadata.SetReader(policydata.NewReader(store, dir))
	t.Cleanup(func() { tadata.SetReader(nil) })
	return mem
}

func TestReadProvisioned(t *testing.T) {
	mem := useTestTA(t)
	ctx := context.Background()
	d, err := readProvisioned(ctx, testSupi, "01010203", "internet")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.flowRules) != 2 || d.sliceCharging["chargingMethod"] != "Offline" {
		t.Errorf("flow rules %v, slice charging %v", d.flowRules, d.sliceCharging)
	}
	if d.flowCharging[0] != nil || d.flowCharging[1]["chargingMethod"] != "Online" {
		t.Errorf("flow charging = %v, want only the second rule's", d.flowCharging)
	}
	if _, err = readProvisioned(ctx, "imsi-208930000000099", "01010203", "internet"); err != nil {
		t.Errorf("unknown subscriber: %v, want no data and no error", err)
	}
	mem.SetErr(taconn.ErrUnavailable)
	if _, err = readProvisioned(ctx, testSupi, "01010203", "internet"); !errors.Is(err, taconn.ErrUnavailable) {
		t.Errorf("TA down: %v, want ErrUnavailable", err)
	}
}

// The session was accepted without its charging when the TA failed.
func TestCreateSmPolicyFailsWithoutTA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	useTestTA(t).SetErr(taconn.ErrUnavailable)

	pcf := &pcf_context.PCFContext{}
	ue, err := pcf.NewPCFUe(testSupi)
	if err != nil {
		t.Fatal(err)
	}
	ue.UdrUri = "http://udr.invalid"
	plmn := models.PlmnIdNid{Mcc: "208", Mnc: "93"}
	ue.AMPolicyData["am"] = &pcf_context.UeAMPolicyData{
		AccessType: models.AccessType__3_GPP_ACCESS, ServingPlmn: &plmn,
	}
	old := &pcf_context.UeSmPolicyData{SmPolicyData: &models.SmPolicyData{}}
	ue.SmPolicyData[testSupi+"-1"] = old

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	(&Processor{PCF: contextOnly{ctx: pcf}}).HandleCreateSmPolicyRequest(c, models.SmPolicyContextData{
		Supi: testSupi, PduSessionId: 1, Dnn: "internet", SliceInfo: &models.Snssai{Sst: 1, Sd: "010203"},
		AccessType: models.AccessType__3_GPP_ACCESS, ServingNetwork: &plmn,
	})
	var pd models.ProblemDetails
	if err = json.Unmarshal(w.Body.Bytes(), &pd); err != nil || w.Code != 500 || pd.Cause != "SYSTEM_FAILURE" {
		t.Errorf("status %d, body %s, want 500 SYSTEM_FAILURE", w.Code, w.Body.String())
	}
	if ue.SmPolicyData[testSupi+"-1"] != old {
		t.Error("the rejected request changed the UE's policies")
	}
}

// PCF read a field of the nil response when UDR answered 500 or was gone.
func TestReadInfluenceDataUDRFailure(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusInternalServerError)
		if _, err := w.Write([]byte(`{"status":500}`)); err != nil {
			t.Error(err)
		}
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true) // SBI is HTTP/2, also without TLS
	srv.Start()
	defer srv.Close()
	req := &DataRepository.ReadInfluenceDataRequest{Supis: []string{testSupi}}
	for name, uri := range map[string]string{"500": srv.URL, "unreachable": "http://127.0.0.1:1"} {
		t.Run(name, func(t *testing.T) {
			if got := readInfluenceData(context.Background(), util.GetNudrClient(uri), req); got != nil {
				t.Errorf("influence data = %v, want none", got)
			}
		})
	}
}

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
