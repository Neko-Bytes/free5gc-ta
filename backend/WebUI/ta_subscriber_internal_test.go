package WebUI

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	"github.com/gin-gonic/gin"

	"github.com/free5gc/openapi/models"
)

const (
	testSupi = "imsi-208930000000001"
	testPlmn = "20893"
)

// fakeOwners hands out owners with home DIDs like provision.HomeDIDs.
type fakeOwners struct {
	mu        sync.Mutex
	next      uint64
	retireErr error
}

func (f *fakeOwners) NewOwner(context.Context) (uint64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	return 100 + f.next, fmt.Sprintf("did:web:test:ue:%032x", 100+f.next), nil
}

func (f *fakeOwners) Retire(context.Context, string) error { return f.retireErr }

// useTestTA connects the handlers to an in-memory TA for one test.
func useTestTA(t *testing.T) (*tastore.MemBackend, *tastore.Store) {
	t.Helper()
	return useTestTAWith(t, &fakeOwners{})
}

func useTestTAWith(t *testing.T, owners *fakeOwners) (*tastore.MemBackend, *tastore.Store) {
	t.Helper()
	cdrDir = t.TempDir() + "/" // a delete removes CDR files: never the host's
	mem := tastore.NewMemBackend()
	store := tastore.New(mem)
	dir := directory.New(store, 1, directory.Options{CacheTTL: -1})
	SetTrustAnchor(provision.New(owners, store, dir, provision.Options{}))
	t.Cleanup(func() { SetTrustAnchor(nil) })
	return mem, store
}

func sampleSubs() *SubsData {
	slice := func(sd string) models.SessionManagementSubscriptionData {
		return models.SessionManagementSubscriptionData{
			SingleNssai: &models.Snssai{Sst: 1, Sd: sd},
			DnnConfigurations: map[string]models.DnnConfiguration{
				"internet": {PduSessionTypes: &models.PduSessionTypes{DefaultSessionType: models.PduSessionType_IPV4}},
			},
		}
	}
	return &SubsData{
		WebAuthenticationSubscription: WebAuthenticationSubscription{
			AuthenticationMethod: models.AuthMethod__5_G_AKA,
			PermanentKey:         &PermanentKey{PermanentKeyValue: "8baf473f2f8fd09487cccbd7097c6862"},
			Opc:                  &Opc{OpcValue: "8e27b6af0e692e750f32667a3b14605d"},
			SequenceNumber:       "000000000023",
		},
		AccessAndMobilitySubscriptionData: models.AccessAndMobilitySubscriptionData{
			Gpsis: []string{"msisdn-0900000000"},
		},
		SessionManagementSubscriptionData: []models.SessionManagementSubscriptionData{slice("010203"), slice("112233")},
		SmPolicyData: models.SmPolicyData{SmPolicySnssaiData: map[string]models.SmPolicySnssaiData{
			"01010203": {SmPolicyDnnData: map[string]models.SmPolicyDnnData{"internet.x": {Dnn: "internet.x"}}},
		}},
		FlowRules: []FlowRule{{Filter: "1.1.1.1/32", Precedence: 128, Snssai: "01010203", Dnn: "internet", QosRef: 1}},
	}
}

func TestTaSaveAndGetRoundTrip(t *testing.T) {
	_, store := useTestTA(t)
	ctx := context.Background()
	in := sampleSubs()

	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, in, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := in.SmPolicyData.SmPolicySnssaiData["01010203"].SmPolicyDnnData["internet.x"]; !ok {
		t.Fatal("TaSaveSubscriber changed the caller's data (DNN escaping must work on a copy)")
	}

	out, err := TaGetSubscriber(ctx, testSupi, testPlmn)
	if err != nil {
		t.Fatal(err)
	}
	if opc := out.WebAuthenticationSubscription.Opc; opc == nil ||
		opc.OpcValue != in.WebAuthenticationSubscription.Opc.OpcValue {
		t.Errorf("webAuth not restored: %+v", out.WebAuthenticationSubscription)
	}
	if len(out.SessionManagementSubscriptionData) != 2 {
		t.Errorf("got %d slices, want 2 (the old code kept only the first)", len(out.SessionManagementSubscriptionData))
	}
	if _, ok := out.SmPolicyData.SmPolicySnssaiData["01010203"].SmPolicyDnnData["internet.x"]; !ok {
		t.Errorf("DNN key not unescaped for the UI: %+v", out.SmPolicyData)
	}
	if len(out.FlowRules) != 1 || out.FlowRules[0].Filter != "1.1.1.1/32" {
		t.Errorf("flow rules = %+v", out.FlowRules)
	}
	if out.QosFlows == nil || out.ChargingDatas == nil {
		t.Error("empty lists must be [] for the frontend, not null")
	}

	// In the TA the DNN is escaped, as in MongoDB and as the UDR expects.
	s, err := ownerOf(ctx, testSupi)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(ctx, tastore.Key{Owner: s, Category: schema.CatPolicyData, Name: "smPolicy"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"internet_x"`) {
		t.Errorf("stored smPolicy = %s, want the escaped DNN key internet_x", raw)
	}
}

func TestTaPutRemovesDroppedSlice(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	in := sampleSubs()
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, in, true, ""); err != nil {
		t.Fatal(err)
	}
	in.SessionManagementSubscriptionData = in.SessionManagementSubscriptionData[:1]
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, in, false, ""); err != nil {
		t.Fatal(err)
	}
	out, err := TaGetSubscriber(ctx, testSupi, testPlmn)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.SessionManagementSubscriptionData) != 1 {
		t.Fatalf("got %d slices after PUT with 1, want 1", len(out.SessionManagementSubscriptionData))
	}
}

func TestTaListAndDelete(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, ""); err != nil {
		t.Fatal(err)
	}
	list, err := TaListAllSubscribersIE(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = (%+v, %v)", list, err)
	}
	if want := (SubsListIE{PlmnID: testPlmn, UeId: testSupi, Gpsi: "msisdn-0900000000"}); list[0] != want {
		t.Errorf("list[0] = %+v, want %+v", list[0], want)
	}

	if err = TaDeleteSubscriber(ctx, testSupi); err != nil {
		t.Fatal(err)
	}
	if _, err = TaGetSubscriber(ctx, testSupi, testPlmn); !errors.Is(err, provision.ErrNotFound) {
		t.Fatalf("Get after delete: error = %v, want ErrNotFound", err)
	}
	if err = TaDeleteSubscriber(ctx, testSupi); err != nil {
		t.Errorf("deleting a subscriber that is not in the TA must not fail: %v", err)
	}
}

func TestTaErrorStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	status := func(err error) int {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		return taErrorResponse(c, testSupi, err)
	}

	// Not connected: 503.
	SetTrustAnchor(nil)
	err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, "")
	if got := status(err); got != http.StatusServiceUnavailable {
		t.Errorf("not connected: status %d, want 503 (err %v)", got, err)
	}

	mem, _ := useTestTA(t)
	// Created twice: 409.
	if err = TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, ""); err != nil {
		t.Fatal(err)
	}
	err = TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, "")
	if got := status(err); got != http.StatusConflict {
		t.Errorf("duplicate: status %d, want 409 (err %v)", got, err)
	}

	// Bad input: 400, and no panic without permanentKey.
	bad := sampleSubs()
	bad.WebAuthenticationSubscription.PermanentKey = nil
	err = TaSaveSubscriber(ctx, "imsi-2", testPlmn, bad, true, "")
	if got := status(err); got != http.StatusBadRequest {
		t.Errorf("no permanentKey: status %d, want 400 (err %v)", got, err)
	}
	noSlice := sampleSubs()
	noSlice.SessionManagementSubscriptionData[0].SingleNssai = nil
	err = TaSaveSubscriber(ctx, "imsi-3", testPlmn, noSlice, true, "")
	if got := status(err); got != http.StatusBadRequest {
		t.Errorf("no singleNssai: status %d, want 400 (err %v)", got, err)
	}

	// TA failure: 500.
	mem.SetErr(taconn.ErrUnavailable)
	err = TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), false, "")
	if got := status(err); got != http.StatusInternalServerError {
		t.Errorf("TA down: status %d, want 500 (err %v)", got, err)
	}
}

// ownerOf returns the TA owner of a subscriber.
func ownerOf(ctx context.Context, supi string) (uint64, error) {
	p, err := trustAnchor()
	if err != nil {
		return 0, err
	}
	s, err := p.Lookup(ctx, supi)
	return s.Owner, err
}

// A PATCH changes in MongoDB everything but flow rules, QoS flows and charging data;
// the TA must keep those too (PCF and CHF read them).
func TestTaPatchKeepsFlowRules(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, ""); err != nil {
		t.Fatal(err)
	}
	patch := sampleSubs()
	patch.FlowRules = nil
	patch.AccessAndMobilitySubscriptionData.Gpsis = []string{"msisdn-0911111111"}
	if err := TaPatchSubscriber(ctx, testSupi, testPlmn, patch); err != nil {
		t.Fatal(err)
	}
	out, err := TaGetSubscriber(ctx, testSupi, testPlmn)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.FlowRules) != 1 {
		t.Errorf("flow rules after PATCH = %v, want the stored one kept", out.FlowRules)
	}
	if g := out.AccessAndMobilitySubscriptionData.Gpsis; len(g) != 1 || g[0] != "msisdn-0911111111" {
		t.Errorf("amData not patched: gpsis %v", g)
	}
}

func TestTaRowsForTenant(t *testing.T) {
	row := func(ue, tenant string) taRow { return taRow{SubsListIE{UeId: ue, PlmnID: testPlmn}, tenant} }
	rows := []taRow{row("imsi-1", "A"), row("imsi-2", "B"), row("imsi-3", "")} // imsi-3: no tenant record
	tests := map[string]struct {
		admin  bool
		tenant string
		want   []string
	}{
		"admin sees all":                       {true, "X", []string{"imsi-1", "imsi-2", "imsi-3"}},
		"tenant A sees its own":                {false, "A", []string{"imsi-1"}},
		"unknown tenant sees nothing":          {false, "C", nil},
		"empty tenant does not see untenanted": {false, "", nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, r := range taRowsForTenant(rows, tc.admin, tc.tenant) {
				got = append(got, r.UeId)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("rows = %v, want %v", got, tc.want)
			}
		})
	}
}

// The tenant given at creation is stored in the TA and comes back in the list rows;
// a PUT without a tenant keeps it (decisions D35).
func TestTaTenantStoredAndKept(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, "tenant-A"); err != nil {
		t.Fatal(err)
	}
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), false, ""); err != nil {
		t.Fatal(err)
	}
	rows, err := taListRows(ctx)
	if err != nil || len(rows) != 1 || rows[0].tenantId != "tenant-A" {
		t.Fatalf("rows = (%+v, %v), want one row of tenant-A", rows, err)
	}
}

// The answer to a failed TA step carries neither the SUPI nor internal error text.
func TestTaErrorResponseHidesInternals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	err := errors.New("provision put (owner 105): " + testSupi + ": rpc error: code = Internal")
	if got := taErrorResponse(c, testSupi, err); got != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", got)
	}
	if body := w.Body.String(); strings.Contains(body, testSupi) || strings.Contains(body, "owner 105") {
		t.Errorf("answer leaks internals: %s", body)
	}
}

// The GPSI goes into the TA's index: GPSI -> SUPI works without MongoDB, and a second
// subscriber with the same GPSI is refused with 400 "duplicate gpsi" (decisions D34).
func TestTaGPSIIndex(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mem, _ := useTestTA(t)
	ctx := context.Background()
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, ""); err != nil {
		t.Fatal(err)
	}
	if supi, err := gpsiToSupi(ctx, "msisdn-0900000000"); err != nil || supi != testSupi {
		t.Fatalf("gpsiToSupi = (%q, %v), want %s", supi, err, testSupi)
	}
	if supi, err := gpsiToSupi(ctx, "msisdn-0911111111"); err != nil || supi != "" {
		t.Errorf("unknown GPSI = (%q, %v), want empty and no error", supi, err)
	}
	if supi, ierr := gpsiToSupi(ctx, testSupi); ierr != nil || supi != testSupi {
		t.Errorf("an IMSI must pass unchanged, got (%q, %v)", supi, ierr)
	}

	err := TaSaveSubscriber(ctx, "imsi-208930000000002", testPlmn, sampleSubs(), true, "")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	if got := taErrorResponse(c, "imsi-208930000000002", err); got != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "duplicate gpsi") {
		t.Errorf("same GPSI twice: %d %s (err %v), want 400 duplicate gpsi", got, w.Body.String(), err)
	}

	// A TA failure is an error, not "unknown GPSI" (which would answer 404).
	mem.SetErr(errors.New("TA down"))
	if _, err = gpsiToSupi(ctx, "msisdn-0900000000"); err == nil {
		t.Error("gpsiToSupi hid a TA failure")
	}
}

// An empty GPSI field arrives as "msisdn-" (found in the container lab, LOG.md 2026-12-10).
// It means "no GPSI": several such subscribers must not collide in the GPSI index.
func TestTaEmptyGPSIIsNone(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	for _, supi := range []string{"imsi-208930000000011", "imsi-208930000000012"} {
		in := sampleSubs()
		in.AccessAndMobilitySubscriptionData.Gpsis = []string{"msisdn-"}
		if err := TaSaveSubscriber(ctx, supi, testPlmn, in, true, ""); err != nil {
			t.Fatalf("create %s with an empty GPSI: %v", supi, err)
		}
	}
	if supi, err := gpsiToSupi(ctx, "msisdn-"); err != nil || supi != "" {
		t.Errorf(`index entry for "msisdn-" = (%q, %v), want none`, supi, err)
	}
}

// PATCH merges like MongoDB's RestfulAPIMergePatch: fields the body leaves out stay.
func TestTaPatchMergesRecords(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	in := sampleSubs()
	in.AccessAndMobilitySubscriptionData.SubscribedUeAmbr = &models.AmbrRm{Uplink: "1 Gbps", Downlink: "2 Gbps"}
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, in, true, ""); err != nil {
		t.Fatal(err)
	}
	patch := sampleSubs() // no SubscribedUeAmbr
	patch.AccessAndMobilitySubscriptionData.Gpsis = []string{"msisdn-0922222222"}
	if err := TaPatchSubscriber(ctx, testSupi, testPlmn, patch); err != nil {
		t.Fatal(err)
	}
	out, err := TaGetSubscriber(ctx, testSupi, testPlmn)
	if err != nil {
		t.Fatal(err)
	}
	am := out.AccessAndMobilitySubscriptionData
	if am.SubscribedUeAmbr == nil || am.SubscribedUeAmbr.Uplink != "1 Gbps" || am.Gpsis[0] != "msisdn-0922222222" {
		t.Errorf("amData after PATCH = %+v, want ambr kept and gpsis patched", am)
	}
	// PATCH never changed the identity map: the GPSI index still has the old GPSI.
	if supi, gerr := gpsiToSupi(ctx, "msisdn-0900000000"); gerr != nil || supi != testSupi {
		t.Errorf("PATCH changed the GPSI index (%q, %v)", supi, gerr)
	}
	if err = TaPatchSubscriber(ctx, "imsi-208930000000009", testPlmn, patch); !errors.Is(err, provision.ErrNotFound) {
		t.Errorf("PATCH of an unknown subscriber: %v, want ErrNotFound", err)
	}
}

func TestTaScansForIPCheckAndCharging(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	other := sampleSubs()
	other.AccessAndMobilitySubscriptionData.Gpsis = []string{"msisdn-0933333333"}
	other.ChargingDatas = []ChargingData{
		{Snssai: "01010203", Dnn: "", Filter: "", ChargingMethod: "Online", Quota: "100", UnitCost: "1"},
		{Snssai: "01010203", Dnn: "internet", Filter: "", ChargingMethod: "Offline", Quota: "5", UnitCost: "1"},
	}
	if err := TaSaveSubscriber(ctx, testSupi, testPlmn, sampleSubs(), true, ""); err != nil {
		t.Fatal(err)
	}
	if err := TaSaveSubscriber(ctx, "imsi-208930000000002", testPlmn, other, true, ""); err != nil {
		t.Fatal(err)
	}

	sms, err := TaSmDataOfOthers(ctx, testSupi)
	if err != nil || len(sms) != 2 { // the other subscriber's two slices
		t.Fatalf("TaSmDataOfOthers = (%d slices, %v), want 2", len(sms), err)
	}

	docs, err := TaChargingDocs(ctx, "Offline")
	if err != nil || len(docs) != 1 {
		t.Fatalf("TaChargingDocs(Offline) = (%v, %v), want 1 doc", docs, err)
	}
	if d := docs[0]; d["quota"] != "0" || d["dnn"] != "" || d["ueId"] != "imsi-208930000000002" {
		t.Errorf("offline doc = %v, want quota 0, dnn cleared, ueId set (MongoDB shape)", d)
	}
}
