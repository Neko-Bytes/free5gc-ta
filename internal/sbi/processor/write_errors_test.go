package processor

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/udr/internal/database"
	"github.com/free5gc/udr/internal/database/tasdkdb"
)

// fakeDB answers every write with existed and err. The handlers under test call no other
// method; if one does, the nil embedded interface panics and the test fails.
type fakeDB struct {
	database.DbConnector
	existed bool
	err     error
}

func (f fakeDB) PutDataToDB(string, bson.M, map[string]interface{}) (bool, error) {
	return f.existed, f.err
}

func (f fakeDB) PatchDataToDBAndNotify(string, string, []models.PatchItem, bson.M) (
	map[string]interface{}, map[string]interface{}, error,
) {
	return nil, nil, f.err
}

func (f fakeDB) MergePatchDataToDB(string, bson.M, map[string]interface{}) error { return f.err }

func (f fakeDB) JSONPatchExtendDataToDB(string, bson.M, []byte, string) error { return f.err }

func (f fakeDB) DeleteOneFromDB(string, bson.M) error { return f.err }

// Reads after a successful write (PATCH policy sm-data reads the result back).
func (f fakeDB) GetDataFromDB(string, bson.M) (map[string]interface{}, *models.ProblemDetails) {
	if f.err != nil {
		return nil, database.ProblemFor(f.err)
	}
	return map[string]interface{}{}, nil
}

func (f fakeDB) GetManyFromDB(string, bson.M) ([]map[string]interface{}, error) {
	if f.err != nil {
		return nil, f.err
	}
	return []map[string]interface{}{}, nil
}

func (f fakeDB) GetManyFromDBWithArg(coll string, filter bson.M, _ int) ([]map[string]interface{}, error) {
	return f.GetManyFromDB(coll, filter)
}

const testUe = "imsi-208930000000001"

// run calls one handler with db and returns the status the client gets.
func run(db fakeDB, h func(*Processor, *gin.Context)) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	h(&Processor{DbConnector: db}, c)
	c.Writer.WriteHeaderNow() // c.Status alone does not reach the recorder
	return w
}

// A failed write used to be answered with 204/200 (logged only), with 403 for any error,
// or with 500 for an unknown subscriber. Now the status follows the error
// (database.ProblemFor): TS 29.504 clients see 404 for an unknown subscriber.
func TestWriteErrorsReachTheClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	patch := []models.PatchItem{{Op: models.PatchOperation_REPLACE, Path: "/x", Value: 1}}
	handlers := map[string]func(*Processor, *gin.Context){
		"PUT amf-3gpp-access": func(p *Processor, c *gin.Context) {
			p.CreateAmfContext3gppProcedure(c, "coll", testUe, models.Amf3GppAccessRegistration{})
		},
		"PATCH amf-3gpp-access": func(p *Processor, c *gin.Context) {
			p.AmfContext3gppProcedure(c, "coll", testUe, patch)
		},
		"PUT amf-non-3gpp-access": func(p *Processor, c *gin.Context) {
			p.CreateAmfContextNon3gppProcedure(c, models.AmfNon3GppAccessRegistration{}, "coll", testUe)
		},
		"PATCH amf-non-3gpp-access": func(p *Processor, c *gin.Context) {
			p.AmfContextNon3gppProcedure(c, testUe, "coll", patch, bson.M{"ueId": testUe})
		},
		"PATCH authentication-subscription (SQN)": func(p *Processor, c *gin.Context) {
			p.ModifyAuthenticationProcedure(c, "coll", testUe, patch)
		},
		"PUT authentication-status": func(p *Processor, c *gin.Context) {
			p.CreateAuthenticationStatusProcedure(c, "coll", testUe, bson.M{})
		},
		"PUT sor-data": func(p *Processor, c *gin.Context) {
			p.CreateAuthenticationSoRProcedure(c, "coll", testUe, bson.M{})
		},
		"PUT smsf-3gpp-access": func(p *Processor, c *gin.Context) {
			p.CreateSmsfContext3gppProcedure(c, "coll", testUe, models.SmsfRegistration{})
		},
		"PUT smsf-non-3gpp-access": func(p *Processor, c *gin.Context) {
			p.CreateSmsfContextNon3gppProcedure(c, models.SmsfRegistration{}, "coll", testUe)
		},
		"PUT smf-registration": func(p *Processor, c *gin.Context) {
			p.CreateSmfContextNon3gppProcedure(c, models.SmfRegistration{}, "coll", testUe, 1)
		},
		"PATCH pp-data": func(p *Processor, c *gin.Context) {
			p.ModifyPpDataProcedure(c, "coll", testUe, patch)
		},
		"PATCH operator-specific-data": func(p *Processor, c *gin.Context) {
			p.PatchOperSpecDataProcedure(c, "coll", testUe, patch)
		},
		"PUT policy operator-specific-data": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdOperatorSpecificDataPutProcedure(c, "coll", testUe,
				map[string]models.OperatorSpecificDataContainer{})
		},
		"PATCH policy operator-specific-data": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdOperatorSpecificDataPatchProcedure(c, "coll", testUe, patch)
		},
		"PUT ue-policy-set": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdUePolicySetPutProcedure(c, "coll", testUe, models.UePolicySet{})
		},
		"PATCH policy sm-data": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdSmDataPatchProcedure(c, "coll", testUe, map[string]models.UsageMonData{"l1": {}})
		},
		"PATCH ue-policy-set": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdUePolicySetPatchProcedure(c, "coll", testUe, models.UePolicySet{})
		},
	}
	errs := map[string]struct {
		err    error
		status int
	}{
		"unknown subscriber": {fmt.Errorf("resolve: %w", tasdkdb.ErrUserNotFound), http.StatusNotFound},
		"bad patch":          {fmt.Errorf("%w: test", tasdkdb.ErrBadPatch), http.StatusForbidden},
		"TA failure":         {errors.New("TA down"), http.StatusInternalServerError},
	}
	for hname, h := range handlers {
		for ename, e := range errs {
			t.Run(hname+"/"+ename, func(t *testing.T) {
				if w := run(fakeDB{err: e.err}, h); w.Code != e.status {
					t.Errorf("status %d, want %d (body %s)", w.Code, e.status, w.Body.String())
				}
			})
		}
	}
}

// PUT ue-policy-set answered 201 also for an update, and 201 after a failed write.
func TestUePolicySetPutStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	put := func(p *Processor, c *gin.Context) {
		p.PolicyDataUesUeIdUePolicySetPutProcedure(c, "coll", testUe, models.UePolicySet{})
	}
	if w := run(fakeDB{existed: false}, put); w.Code != http.StatusCreated {
		t.Errorf("create: status %d, want 201", w.Code)
	}
	if w := run(fakeDB{existed: true}, put); w.Code != http.StatusNoContent {
		t.Errorf("update: status %d, want 204", w.Code)
	}
}

// PATCH policy sm-data answered 204 and then wrote 403 on success (missing return).
func TestSmDataPatchSuccessIs204(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := run(fakeDB{}, func(p *Processor, c *gin.Context) {
		p.PolicyDataUesUeIdSmDataPatchProcedure(c, "coll", testUe, map[string]models.UsageMonData{"l1": {}})
	})
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("status %d body %q, want 204 and no body", w.Code, w.Body.String())
	}
}

// A trust anchor failure must not look like "no data" (200, 404), a refusal (403) or a
// done delete (204), and its internal text must not reach the client (D45, D46).
func TestTAFailureIs500WithoutInternals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "read owner=7 cat=0x03"
	handlers := map[string]func(*Processor, *gin.Context){
		"GET pfds": func(p *Processor, c *gin.Context) { p.GetApplicationDataPfdsFromDBProcedure(c, nil) },
		"GET pfds by app": func(p *Processor, c *gin.Context) {
			p.GetApplicationDataPfdsFromDBProcedure(c, []string{"app"})
		},
		"GET bdt-data": func(p *Processor, c *gin.Context) { p.PolicyDataBdtDataGetProcedure(c, "coll") },
		"PUT bdt-data": func(p *Processor, c *gin.Context) {
			p.PolicyDataBdtDataBdtReferenceIdPutProcedure(c, "coll", "b1", models.BdtData{})
		},
		"GET smf-registrations": func(p *Processor, c *gin.Context) { p.QuerySmfRegListProcedure(c, "coll", testUe) },
		"GET sm-data": func(p *Processor, c *gin.Context) {
			p.QuerySmDataProcedure(c, "coll", testUe, "20893", models.Snssai{}, "")
		},
		"GET influence-data": func(p *Processor, c *gin.Context) {
			p.ApplicationDataInfluenceDataGetProcedure(c, "coll", []bson.M{{"dnn": "internet"}})
		},
		"PUT influence-data": func(p *Processor, c *gin.Context) {
			p.ApplicationDataInfluenceDataInfluenceIdPutProcedure(c, "coll", "i1", &models.TrafficInfluData{})
		},
		"DELETE influence-data": func(p *Processor, c *gin.Context) {
			p.ApplicationDataInfluenceDataInfluenceIdDeleteProcedure(c, "coll", "i1")
		},
		"GET usage-monitoring": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdSmDataUsageMonIdGetProcedure(c, "coll", "l1", testUe)
		},
		"PUT usage-monitoring": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdSmDataUsageMonIdPutProcedure(c, "coll", testUe, "l1", models.UsageMonData{})
		},
		"GET ue-policy-set": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdUePolicySetGetProcedure(c, "coll", testUe)
		},
		"DELETE usage-monitoring": func(p *Processor, c *gin.Context) {
			p.PolicyDataUesUeIdSmDataUsageMonIdDeleteProcedure(c, "coll", testUe, "l1")
		},
		"DELETE pfd": func(p *Processor, c *gin.Context) {
			p.DeleteApplicationDataIndividualPfdFromDBProcedure(c, "app")
		},
		"DELETE bdt-data": func(p *Processor, c *gin.Context) {
			p.PolicyDataBdtDataBdtReferenceIdDeleteProcedure(c, "coll", "b1")
		},
		"DELETE smf-registration": func(p *Processor, c *gin.Context) {
			p.DeleteSmfContextProcedure(c, "coll", testUe, "1")
		},
		"DELETE smsf-3gpp-access": func(p *Processor, c *gin.Context) {
			p.DeleteSmsfContext3gppProcedure(c, "coll", testUe)
		},
		"DELETE smsf-non-3gpp-access": func(p *Processor, c *gin.Context) {
			p.DeleteSmsfContextNon3gppProcedure(c, "coll", testUe)
		},
	}
	for name, h := range handlers {
		t.Run(name, func(t *testing.T) {
			w := run(fakeDB{err: errors.New(secret)}, h)
			if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), secret) {
				t.Errorf("status %d body %s, want 500 without the internal text", w.Code, w.Body.String())
			}
		})
	}
}

// keyDB is a DbConnector that builds real schema keys, as tasdkdb does: a handler that
// sends the wrong collection or parameter gets an error, which fakeDB cannot show.
type keyDB struct {
	database.DbConnector
	recs map[string]map[string]interface{}
}

func (k keyDB) key(coll string, filter bson.M) (string, error) {
	r, err := schema.Lookup(coll)
	if err != nil {
		return "", err
	}
	params := schema.Params{}
	for n, v := range filter {
		params[n] = fmt.Sprint(v)
	}
	return r.Key(params)
}

func (k keyDB) GetDataFromDB(coll string, filter bson.M) (map[string]interface{}, *models.ProblemDetails) {
	key, err := k.key(coll, filter)
	if err != nil {
		return nil, database.ProblemFor(err)
	}
	if k.recs[key] == nil {
		return nil, database.ProblemFor(tastore.ErrNotFound)
	}
	return k.recs[key], nil
}

func (k keyDB) PutDataToDB(coll string, filter bson.M, data map[string]interface{}) (bool, error) {
	key, err := k.key(coll, filter)
	if err != nil {
		return false, err
	}
	k.recs[key] = data
	return false, nil
}

func (k keyDB) MergePatchDataToDB(coll string, filter bson.M, patch map[string]interface{}) error {
	key, err := k.key(coll, filter)
	if err != nil {
		return err
	}
	for n, v := range patch {
		k.recs[key][n] = v
	}
	return nil
}

func (k keyDB) GetManyFromDB(string, bson.M) ([]map[string]interface{}, error) {
	return []map[string]interface{}{}, nil
}

// PATCH sm-data with usage-monitoring data always answered 500: the handler built the key
// from limitId, the schema from usageMonId.
func TestSmDataPatchStoresUsageMonData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	k := keyDB{recs: map[string]map[string]interface{}{
		"smPolicy":    {},
		"usageMon_l1": {"limitId": "l1", "ueId": testUe},
	}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	(&Processor{DbConnector: k}).PolicyDataUesUeIdSmDataPatchProcedure(c, "policyData.ues.smData.usageMonData",
		testUe, map[string]models.UsageMonData{"l1": {UmLevel: "SERVICE_LEVEL"}, "l2": {}})
	c.Writer.WriteHeaderNow()
	if w.Code != http.StatusNoContent {
		t.Fatalf("status %d body %s, want 204", w.Code, w.Body.String())
	}
	if r := k.recs["usageMon_l1"]; r["umLevel"] != "SERVICE_LEVEL" || r["ueId"] != testUe {
		t.Errorf("limit l1 = %v, want umLevel merged in", r)
	}
	if r := k.recs["usageMon_l2"]; r["limitId"] != "l2" {
		t.Errorf("new limit l2 = %v, want it added", r)
	}
}
