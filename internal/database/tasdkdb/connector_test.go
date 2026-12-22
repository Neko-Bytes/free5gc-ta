package tasdkdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/util/mongoapi"
)

const (
	authColl   = "subscriptionData.authenticationData.authenticationSubscription"
	amDataColl = "subscriptionData.provisionedData.amData"
	smDataColl = "subscriptionData.provisionedData.smData"
	smfRegColl = "subscriptionData.contextData.smfRegistrations"
	identColl  = "subscriptionData.identityData"
	inflColl   = "applicationData.influenceData"

	ue        = "imsi-208930000000001"
	ueOwner   = uint64(7)
	coreOwner = uint64(1)
)

// newTestConnector returns a connected Connector on an in-memory TA with one
// subscriber (ue -> owner 7) in the phonebook.
func newTestConnector(t *testing.T) (*Connector, *tastore.MemBackend) {
	t.Helper()
	b := tastore.NewMemBackend()
	store := tastore.New(b)
	// Cache off, so a simulated TA failure is seen on every call.
	dir := directory.New(store, coreOwner, directory.Options{CacheTTL: -1})
	if err := dir.Register(context.Background(), ue, directory.Entry{OwnerID: ueOwner}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	c := New()
	c.b.Store(&backend{store: store, dir: dir, coreOwner: coreOwner})
	return c, b
}

// seed stores a record in tasdk's envelope without going through the connector.
func seed(b *tastore.MemBackend, l taconn.Location, data []byte) {
	b.SetRaw(l, []byte(`{"tasdk":1,"d":`+string(data)+`}`))
}

func ueLoc(cat byte, key string) taconn.Location {
	return taconn.Location{Owner: ueOwner, Category: cat, Key: key}
}

func wantProblem(t *testing.T, pd *models.ProblemDetails, status int32, cause string) {
	t.Helper()
	if pd == nil {
		t.Fatalf("no ProblemDetails, want %d %s", status, cause)
	}
	if pd.Status != status || pd.Cause != cause {
		t.Fatalf("ProblemDetails = %d %s (%s), want %d %s", pd.Status, pd.Cause, pd.Detail, status, cause)
	}
}

func TestNotConnectedIs500(t *testing.T) {
	c := New()
	_, pd := c.GetDataFromDB(authColl, bson.M{"ueId": ue})
	wantProblem(t, pd, http.StatusInternalServerError, "SYSTEM_FAILURE")
	_, err := c.GetManyFromDB(smDataColl, bson.M{"ueId": ue, "servingPlmnId": "20893"})
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("GetManyFromDB error = %v, want ErrNotConnected", err)
	}
}

func TestGetUnknownUserIs404UserNotFound(t *testing.T) {
	c, _ := newTestConnector(t)
	_, pd := c.GetDataFromDB(authColl, bson.M{"ueId": "imsi-unknown"})
	wantProblem(t, pd, http.StatusNotFound, "USER_NOT_FOUND")
}

func TestGetMissingDataIs404DataNotFound(t *testing.T) {
	c, _ := newTestConnector(t)
	_, pd := c.GetDataFromDB(authColl, bson.M{"ueId": ue})
	wantProblem(t, pd, http.StatusNotFound, "DATA_NOT_FOUND")
}

func TestTAUnavailableIs500NotNotFound(t *testing.T) {
	c, b := newTestConnector(t)
	b.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))
	_, pd := c.GetDataFromDB(authColl, bson.M{"ueId": ue})
	wantProblem(t, pd, http.StatusInternalServerError, "SYSTEM_FAILURE")
}

func TestUnknownCollectionIs500(t *testing.T) {
	c, _ := newTestConnector(t)
	_, pd := c.GetDataFromDB("subscriptionData.somethingNew", bson.M{"ueId": ue})
	wantProblem(t, pd, http.StatusInternalServerError, "SYSTEM_FAILURE")
}

// PUT replaces the record (D46). The models omit false and empty fields, so with a merge
// purgeFlag=true would survive the next registration of the UE.
func TestPutReportsExistedAndReplaces(t *testing.T) {
	c, _ := newTestConnector(t)
	coll, filter := "subscriptionData.contextData.amf3gppAccess", bson.M{"ueId": ue}

	existed, err := c.PutDataToDB(coll, filter, map[string]interface{}{"amfInstanceId": "a", "purgeFlag": true})
	if err != nil || existed {
		t.Fatalf("first Put = (%v, %v), want (false, nil)", existed, err)
	}
	existed, err = c.PutDataToDB(coll, filter, map[string]interface{}{"amfInstanceId": "b"})
	if err != nil || !existed {
		t.Fatalf("second Put = (%v, %v), want (true, nil)", existed, err)
	}
	got, pd := c.GetDataFromDB(coll, filter)
	if pd != nil {
		t.Fatalf("Get: %+v", pd)
	}
	if len(got) != 1 || got["amfInstanceId"] != "b" {
		t.Errorf("record = %v, want only amfInstanceId=b", got)
	}
}

// "smData_20893" is a key prefix of "smData_208930/...": another PLMN's slices must not show up.
func TestGetManySmDataOnlyThisPLMN(t *testing.T) {
	c, b := newTestConnector(t)
	for _, key := range []string{"smData_20893", "smData_20893/1-010203", "smData_208930", "smData_208930/1-010203"} {
		seed(b, ueLoc(schema.CatSubscriptionData, key), []byte(`{"singleNssai":{"sst":1}}`))
	}
	for _, plmn := range []string{"20893", "208930"} {
		got, err := c.GetManyFromDB(smDataColl, bson.M{"ueId": ue, "servingPlmnId": plmn})
		if err != nil || len(got) != 2 {
			t.Errorf("PLMN %s: got %d records (%v), want its own 2", plmn, len(got), err)
		}
	}
}

func TestPutUnknownUserCreatesNoOwner(t *testing.T) {
	c, b := newTestConnector(t)
	writes := b.Writes()
	_, err := c.PutDataToDB(amDataColl, bson.M{"ueId": "imsi-new", "servingPlmnId": "20893"},
		map[string]interface{}{"a": 1})
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("Put error = %v, want ErrUserNotFound", err)
	}
	if b.Writes() != writes {
		t.Errorf("Put for an unknown user wrote to the TA")
	}
}

func TestPatchSQN(t *testing.T) {
	c, b := newTestConnector(t)
	seed(b, ueLoc(schema.CatSubscriptionData, "auth"), []byte(`{"sequenceNumber":{"sqn":"000000000001"},"k":"x"}`))

	orig, updated, err := c.PatchDataToDBAndNotify(authColl, ue, []models.PatchItem{
		{Op: models.PatchOperation_REPLACE, Path: "/sequenceNumber/sqn", Value: "000000000002"},
	}, bson.M{"ueId": ue})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if orig["sequenceNumber"].(map[string]interface{})["sqn"] != "000000000001" {
		t.Errorf("orig = %v", orig)
	}
	if updated["sequenceNumber"].(map[string]interface{})["sqn"] != "000000000002" || updated["k"] != "x" {
		t.Errorf("new = %v", updated)
	}
}

func TestPatchMissingRecordFailsAndWritesNothing(t *testing.T) {
	c, b := newTestConnector(t)
	writes := b.Writes()
	_, _, err := c.PatchDataToDBAndNotify(authColl, ue, []models.PatchItem{
		{Op: models.PatchOperation_REPLACE, Path: "/x", Value: 1},
	}, bson.M{"ueId": ue})
	if !errors.Is(err, tastore.ErrNotFound) {
		t.Fatalf("Patch error = %v, want tastore.ErrNotFound", err)
	}
	if b.Writes() != writes {
		t.Errorf("failed Patch wrote to the TA")
	}
}

func TestPatchInvalidPathFailsAndWritesNothing(t *testing.T) {
	c, b := newTestConnector(t)
	seed(b, ueLoc(schema.CatSubscriptionData, "auth"), []byte(`{"k":"x"}`))
	writes := b.Writes()
	// RFC 6902: "replace" on a path that does not exist is an error (the old tadb created it).
	_, _, err := c.PatchDataToDBAndNotify(authColl, ue, []models.PatchItem{
		{Op: models.PatchOperation_REPLACE, Path: "/missing/field", Value: 1},
	}, bson.M{"ueId": ue})
	if !errors.Is(err, ErrBadPatch) {
		t.Fatalf("Patch on a missing path: error = %v, want ErrBadPatch", err)
	}
	wantProblem(t, Problem(err), http.StatusForbidden, "MODIFY_NOT_ALLOWED")
	if b.Writes() != writes {
		t.Errorf("failed Patch wrote to the TA")
	}
}

// Write errors reach the Nudr client as these answers (database.ProblemFor uses Problem).
func TestProblemForWriteErrors(t *testing.T) {
	tests := map[string]struct {
		err    error
		status int32
		cause  string
	}{
		"unknown subscriber": {fmt.Errorf("put: %w", ErrUserNotFound), http.StatusNotFound, "USER_NOT_FOUND"},
		"missing record":     {fmt.Errorf("patch: %w", tastore.ErrNotFound), http.StatusNotFound, "DATA_NOT_FOUND"},
		"bad patch":          {fmt.Errorf("%w: test", ErrBadPatch), http.StatusForbidden, "MODIFY_NOT_ALLOWED"},
		"not connected":      {ErrNotConnected, http.StatusInternalServerError, "SYSTEM_FAILURE"},
		"TA failure":         {errors.New("TA down"), http.StatusInternalServerError, "SYSTEM_FAILURE"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) { wantProblem(t, Problem(tc.err), tc.status, tc.cause) })
	}
}

func TestJSONPatchExtendBadPatchWritesNothing(t *testing.T) {
	c, b := newTestConnector(t)
	coll := "policyData.ues.operatorSpecificData"
	seed(b, ueLoc(schema.CatPolicyData, "operatorSpecificData"), []byte(`{"operatorSpecificDataContainerMap":{}}`))
	writes := b.Writes()
	err := c.JSONPatchExtendDataToDB(coll, bson.M{"ueId": ue},
		[]byte(`[{"op":"remove","path":"/missing"}]`), "operatorSpecificDataContainerMap")
	if !errors.Is(err, ErrBadPatch) {
		t.Fatalf("error = %v, want ErrBadPatch", err)
	}
	if b.Writes() != writes {
		t.Errorf("failed patch wrote to the TA")
	}
}

func TestGetManySmDataFiltersLikeMongo(t *testing.T) {
	c, b := newTestConnector(t)
	seed(b, ueLoc(schema.CatSubscriptionData, "auth"), []byte(`{"k":"x"}`)) // must never show up
	seed(b, ueLoc(schema.CatSubscriptionData, "smData_20893"),
		[]byte(`{"singleNssai":{"sst":1,"sd":"010203"},"dnnConfigurations":{"internet":{}}}`))
	seed(b, ueLoc(schema.CatSubscriptionData, "smData_99999"), []byte(`{"singleNssai":{"sst":1}}`))

	filter := bson.M{
		"ueId": ue, "servingPlmnId": "20893",
		"singleNssai.sst":            int32(1),
		"dnnConfigurations.internet": bson.M{"$exists": true},
	}
	got, err := c.GetManyFromDB(smDataColl, filter)
	if err != nil {
		t.Fatalf("GetManyFromDB: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d records, want 1: %v", len(got), got)
	}

	filter["singleNssai.sst"] = int32(2)
	got, err = c.GetManyFromDB(smDataColl, filter)
	if err != nil {
		t.Fatalf("GetManyFromDB sst 2: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("sst 2: got %v, want none", got)
	}
}

// The SMF asks with the SD in lowercase, the webconsole stores it in uppercase (seen in
// TestRegistration). Upstream asks MongoDB with COLLATION_STRENGTH_IGNORE_CASE.
func TestGetManySmDataIgnoreCase(t *testing.T) {
	c, b := newTestConnector(t)
	seed(b, ueLoc(schema.CatSubscriptionData, "smData_20893/1-FEDCBA"),
		[]byte(`{"singleNssai":{"sst":1,"sd":"FEDCBA"},"dnnConfigurations":{"internet":{}}}`))
	filter := bson.M{"ueId": ue, "servingPlmnId": "20893", "singleNssai.sst": int32(1), "singleNssai.sd": "fedcba"}

	got, err := c.GetManyFromDBWithArg(smDataColl, filter, mongoapi.COLLATION_STRENGTH_IGNORE_CASE)
	if err != nil || len(got) != 1 {
		t.Fatalf("ignore case: got %v (err %v), want 1 record", got, err)
	}
	got, err = c.GetManyFromDBWithArg(smDataColl, filter, mongoapi.COLLATION_STRENGTH_DEFAULT)
	if err != nil || len(got) != 0 {
		t.Errorf("default collation: got %v (err %v), want none (exact compare)", got, err)
	}
	got, err = c.GetManyFromDB(smDataColl, filter)
	if err != nil || len(got) != 0 {
		t.Errorf("GetManyFromDB: got %v (err %v), want none (exact compare)", got, err)
	}
	_, err = c.GetManyFromDBWithArg(smDataColl, filter, mongoapi.COLLATION_STRENGTH_IGNORE_DIACRITICS_AND_CASE)
	if !errors.Is(err, ErrNotSupported) {
		t.Errorf("unsupported strength: err %v, want ErrNotSupported", err)
	}
}

func TestGetManyUnknownUserIsEmptyList(t *testing.T) {
	c, _ := newTestConnector(t)
	got, err := c.GetManyFromDB(smDataColl, bson.M{"ueId": "imsi-unknown", "servingPlmnId": "20893"})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("GetManyFromDB = (%v, %v), want empty non-nil list", got, err)
	}
}

func TestSmfRegistrationsListOnlyItsOwnRecords(t *testing.T) {
	c, b := newTestConnector(t)
	seed(b, ueLoc(schema.CatSubscriptionData, "auth"), []byte(`{"k":"x"}`))
	for _, id := range []int32{1, 2} {
		filter := bson.M{"ueId": ue, "pduSessionId": id}
		if _, err := c.PutDataToDB(smfRegColl, filter, map[string]interface{}{"pduSessionId": id}); err != nil {
			t.Fatalf("Put %d: %v", id, err)
		}
	}
	got, err := c.GetManyFromDB(smfRegColl, bson.M{"ueId": ue})
	if err != nil || len(got) != 2 {
		t.Fatalf("GetManyFromDB = (%v, %v), want 2 registrations", got, err)
	}
	if got[0]["pduSessionId"] != float64(1) || got[1]["pduSessionId"] != float64(2) {
		t.Errorf("order/content = %v", got)
	}
}

func TestInfluenceDataAndFilter(t *testing.T) {
	c, _ := newTestConnector(t)
	for _, id := range []string{"inf-1", "inf-2"} {
		data := map[string]interface{}{"influenceId": id, "dnn": "internet"}
		if _, err := c.PutDataToDB(inflColl, bson.M{"influenceId": id}, data); err != nil {
			t.Fatalf("Put %s: %v", id, err)
		}
	}
	// Shape as built in sbi/api_datarepository.go:1165-1204.
	got, err := c.GetManyFromDB(inflColl, bson.M{"$and": []bson.M{
		{"influenceId": bson.M{"$in": []string{"inf-2"}}},
		{"dnn": bson.M{"$in": []string{"internet"}}},
	}})
	if err != nil || len(got) != 1 || got[0]["influenceId"] != "inf-2" {
		t.Fatalf("GetManyFromDB = (%v, %v), want only inf-2", got, err)
	}
}

func TestDeleteThenGetIs404(t *testing.T) {
	c, _ := newTestConnector(t)
	filter := bson.M{"ueId": ue, "servingPlmnId": "20893"}
	if _, err := c.PutDataToDB(amDataColl, filter, map[string]interface{}{"a": 1}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := c.DeleteOneFromDB(amDataColl, filter); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	_, pd := c.GetDataFromDB(amDataColl, filter)
	wantProblem(t, pd, http.StatusNotFound, "DATA_NOT_FOUND")
}

func TestIdentityDataUsesUeIdFromOrFilter(t *testing.T) {
	c, b := newTestConnector(t)
	seed(b, ueLoc(schema.CatSubscriptionData, "identityData"), []byte(`{"supiList":["`+ue+`"]}`))
	// Shape as in processor/query_identity_data_by_supi_or_gpsi_document.go:25-30.
	_, pd := c.GetDataFromDB(identColl, bson.M{"$or": []bson.M{{"gpsi": ue}, {"ueId": ue}}})
	if pd != nil {
		t.Fatalf("GetDataFromDB: %+v", pd)
	}
}

// Identity data asked for by GPSI is found through the GPSI index (decisions D34).
func TestIdentityDataByGPSI(t *testing.T) {
	c, b := newTestConnector(t)
	const gpsi = "msisdn-0900000001"
	seed(b, ueLoc(schema.CatSubscriptionData, "identityData"), []byte(`{"ueId":"`+ue+`","gpsi":"`+gpsi+`"}`))
	byGPSI := func(id string) bson.M { return bson.M{"$or": []bson.M{{"gpsi": id}, {"ueId": id}}} }

	_, pd := c.GetDataFromDB(identColl, byGPSI(gpsi))
	wantProblem(t, pd, 404, "USER_NOT_FOUND") // not in the index yet

	dir := c.b.Load().dir
	if err := dir.RegisterGPSI(context.Background(), gpsi, ue); err != nil {
		t.Fatal(err)
	}
	got, pd := c.GetDataFromDB(identColl, byGPSI(gpsi))
	if pd != nil {
		t.Fatalf("GetDataFromDB by GPSI: %+v", pd)
	}
	if got["ueId"] != ue || got["gpsi"] != gpsi {
		t.Errorf("identity data = %v", got)
	}
	// Other collections never resolve a GPSI (MongoDB stored them by SUPI only).
	_, pd = c.GetDataFromDB(amDataColl, bson.M{"ueId": gpsi, "servingPlmnId": "20893"})
	wantProblem(t, pd, 404, "USER_NOT_FOUND")
}

func TestDeleteOwnerIsNotSupported(t *testing.T) {
	c, _ := newTestConnector(t)
	if err := c.DeleteOwnerFromDB(ue); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("DeleteOwnerFromDB error = %v, want ErrNotSupported", err)
	}
}

// Twenty parallel merge patches, each adding its own field to the same record. Without the
// per-key lock in tastore.Update some fields would be lost (read-modify-write race).
func TestParallelPatchesDoNotLoseFields(t *testing.T) {
	c, _ := newTestConnector(t)
	filter := bson.M{"ueId": ue, "servingPlmnId": "20893"}
	if _, err := c.PutDataToDB(amDataColl, filter, map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			err := c.MergePatchDataToDB(amDataColl, filter, map[string]interface{}{fmt.Sprintf("f%d", i): i})
			if err != nil {
				t.Errorf("Patch %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	got, pd := c.GetDataFromDB(amDataColl, filter)
	if pd != nil {
		t.Fatalf("Get: %+v", pd)
	}
	if len(got) != 20 {
		t.Errorf("record has %d fields, want 20: updates were lost", len(got))
	}
}

const (
	uePolicySetColl = "policyData.ues.uePolicySet"
	opSpecColl      = "policyData.ues.operatorSpecificData"
)

// UePolicySet PATCH is a JSON merge patch (TS 29.519, RFC 7396): nested maps are merged,
// null removes, other sections stay. A top-level replace would drop "s1" below.
func TestMergePatchIsRFC7396(t *testing.T) {
	c, b := newTestConnector(t)
	filter := bson.M{"ueId": ue}
	if _, err := c.PutDataToDB(uePolicySetColl, filter, map[string]interface{}{
		"ueId": ue, "uePolicySections": map[string]interface{}{"s1": "a", "s2": "b"}, "upsis": []interface{}{"x"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.MergePatchDataToDB(uePolicySetColl, filter, map[string]interface{}{
		"uePolicySections": map[string]interface{}{"s2": "B", "s3": "c"}, "upsis": nil,
	}); err != nil {
		t.Fatalf("merge patch: %v", err)
	}
	got, pd := c.GetDataFromDB(uePolicySetColl, filter)
	if pd != nil {
		t.Fatalf("Get: %+v", pd)
	}
	sections, _ := got["uePolicySections"].(map[string]interface{})
	if sections["s1"] != "a" || sections["s2"] != "B" || sections["s3"] != "c" {
		t.Errorf("uePolicySections = %v, want s1=a s2=B s3=c", sections)
	}
	if _, ok := got["upsis"]; ok {
		t.Errorf("upsis = %v, want removed by null", got["upsis"])
	}

	// Patching with what is already there writes nothing (audit log).
	writes := b.Writes()
	if err := c.MergePatchDataToDB(uePolicySetColl, filter, map[string]interface{}{"ueId": ue}); err != nil {
		t.Fatal(err)
	}
	if b.Writes() != writes {
		t.Errorf("no-op merge patch wrote %d times", b.Writes()-writes)
	}
}

// Like mongoapi.RestfulAPIMergePatch: a missing record is not an error, nothing is written.
// An unknown subscriber is an error (UDR never creates owners).
func TestMergePatchMissingRecordAndUser(t *testing.T) {
	c, b := newTestConnector(t)
	if err := c.MergePatchDataToDB(uePolicySetColl, bson.M{"ueId": ue}, map[string]interface{}{"a": 1}); err != nil {
		t.Fatalf("missing record: %v, want nil", err)
	}
	err := c.MergePatchDataToDB(uePolicySetColl, bson.M{"ueId": "imsi-208930000000999"}, map[string]interface{}{"a": 1})
	if !errors.Is(err, ErrUserNotFound) {
		t.Errorf("unknown user: %v, want ErrUserNotFound", err)
	}
	if b.Writes() != 1 { // the phonebook entry from newTestConnector
		t.Errorf("%d writes, want only the phonebook entry", b.Writes())
	}
}

// Operator-specific data: the patch paths are relative to operatorSpecificDataContainerMap,
// and the GET handler reads that field (processor/default.go).
func TestJSONPatchExtendPatchesTheField(t *testing.T) {
	c, _ := newTestConnector(t)
	filter := bson.M{"ueId": ue}
	if _, err := c.PutDataToDB(opSpecColl, filter, map[string]interface{}{
		"ueId": ue, "operatorSpecificDataContainerMap": map[string]interface{}{"k1": map[string]interface{}{"v": 1}},
	}); err != nil {
		t.Fatal(err)
	}
	patch := []byte(`[{"op":"add","path":"/k2","value":{"v":2}},{"op":"replace","path":"/k1/v","value":10}]`)
	if err := c.JSONPatchExtendDataToDB(opSpecColl, filter, patch, "operatorSpecificDataContainerMap"); err != nil {
		t.Fatalf("patch: %v", err)
	}
	got, pd := c.GetDataFromDB(opSpecColl, filter)
	if pd != nil {
		t.Fatalf("Get: %+v", pd)
	}
	m, _ := got["operatorSpecificDataContainerMap"].(map[string]interface{})
	k1, _ := m["k1"].(map[string]interface{})
	k2, _ := m["k2"].(map[string]interface{})
	if k1["v"] != float64(10) || k2["v"] != float64(2) {
		t.Errorf("container map = %v, want k1.v=10 k2.v=2", m)
	}
	if _, top := got["k2"]; top || got["ueId"] != ue {
		t.Errorf("record = %v: patch must stay inside the field, ueId kept", got)
	}

	if err := c.JSONPatchExtendDataToDB(opSpecColl, filter, []byte(`[{"op":"remove","path":"/nope"}]`),
		"operatorSpecificDataContainerMap"); err == nil {
		t.Error("invalid patch: no error")
	}
}

func TestJSONPatchExtendMissingRecordFails(t *testing.T) {
	c, b := newTestConnector(t)
	err := c.JSONPatchExtendDataToDB(opSpecColl, bson.M{"ueId": ue}, []byte(`[{"op":"add","path":"/k","value":1}]`),
		"operatorSpecificDataContainerMap")
	if !errors.Is(err, tastore.ErrNotFound) || b.Writes() != 1 {
		t.Errorf("err = %v, writes = %d; want ErrNotFound and no write", err, b.Writes())
	}
}

// A TA failure on delete must reach the handler (influence data DELETE answers 500).
func TestDeleteOneReportsErrors(t *testing.T) {
	c, b := newTestConnector(t)
	filter := bson.M{"ueId": ue, "servingPlmnId": "20893"}
	if err := c.DeleteOneFromDB(amDataColl, filter); err != nil {
		t.Fatalf("delete missing: %v, want nil", err)
	}
	if _, err := c.PutDataToDB(amDataColl, filter, map[string]interface{}{"a": 1}); err != nil {
		t.Fatal(err)
	}
	b.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))
	if err := c.DeleteOneFromDB(amDataColl, filter); !errors.Is(err, taconn.ErrUnavailable) {
		t.Errorf("delete with TA down: %v, want ErrUnavailable", err)
	}
}

// A TA failure answers 500, and neither the answer nor the error text carries the SUPI
// (the phonebook key "ue-map/<SUPI>" would otherwise reach the log and the Detail).
func TestTAErrorDoesNotLeakTheSUPI(t *testing.T) {
	c, b := newTestConnector(t)
	b.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))
	_, pd := c.GetDataFromDB(amDataColl, bson.M{"ueId": ue, "servingPlmnId": "20893"})
	if pd == nil || pd.Status != 500 {
		t.Fatalf("problem = %+v, want 500", pd)
	}
	if strings.Contains(pd.Detail, ue) {
		t.Errorf("Detail contains the SUPI: %q", pd.Detail)
	}
	// Nor TA internals: the Detail goes to other NFs.
	for _, internal := range []string{"owner=", "taconn", "tastore"} {
		if strings.Contains(pd.Detail, internal) {
			t.Errorf("Detail contains TA internals (%s): %q", internal, pd.Detail)
		}
	}
}
