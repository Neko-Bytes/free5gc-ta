package WebUI

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	"github.com/gin-gonic/gin"

	"github.com/free5gc/openapi/models"
)

const testPath = "/api/subscriber/" + testSupi + "/" + testPlmn

// request sends one request through the real routes. An empty token sends no Token header.
func request(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(context.Background(), method, path, bytes.NewReader(b))
	if token != "" {
		r.Header.Set("Token", token)
	}
	engine := gin.New()
	AddService(engine)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, r)
	return w
}

// tokens returns login tokens of an admin and of a user in tenant A and B.
func tokens(t *testing.T) (admin, userA, userB string) {
	t.Helper()
	if err := InitJwtKey(); err != nil {
		t.Fatal(err)
	}
	return JWT("admin", "u0", "admin-tenant"), JWT("a@x", "u1", "A"), JWT("b@x", "u2", "B")
}

func createFor(t *testing.T, supi, gpsi, tenant string) {
	t.Helper()
	in := sampleSubs()
	in.AccessAndMobilitySubscriptionData.Gpsis = []string{gpsi}
	if err := TaSaveSubscriber(context.Background(), supi, testPlmn, in, true, tenant); err != nil {
		t.Fatal(err)
	}
}

// The by-ID routes answered everybody, with K and OPc. Now they need a login, and a user
// reaches only the subscribers of their tenant.
func TestSubscriberRoutesNeedLoginAndTenant(t *testing.T) {
	useTestTA(t)
	admin, userA, userB := tokens(t)
	createFor(t, testSupi, "msisdn-0900000000", "A")

	rows := []SubsListIE{{PlmnID: testPlmn, UeId: testSupi}}
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, testPath, nil},
		{http.MethodPut, testPath, sampleSubs()},
		{http.MethodPatch, testPath, sampleSubs()},
		{http.MethodDelete, testPath, nil},
		{http.MethodDelete, "/api/subscriber", rows},
	}
	for _, r := range routes {
		for name, tc := range map[string]struct {
			token string
			want  int
		}{
			"no token":     {"", http.StatusUnauthorized},
			"bad token":    {"x.y.z", http.StatusUnauthorized},
			"other tenant": {userB, http.StatusNotFound},
		} {
			t.Run(r.method+" "+r.path+" "+name, func(t *testing.T) {
				if w := request(t, r.method, r.path, tc.token, r.body); w.Code != tc.want {
					t.Errorf("status %d body %s, want %d", w.Code, w.Body.String(), tc.want)
				}
			})
		}
	}
	for name, token := range map[string]string{"admin": admin, "own tenant": userA} {
		if w := request(t, http.MethodGet, testPath, token, nil); w.Code != http.StatusOK {
			t.Errorf("GET as %s: status %d, want 200", name, w.Code)
		}
	}
}

// A subscriber that a user creates with PUT belongs to that user's tenant, as with POST.
func TestPutCreateSetsTenant(t *testing.T) {
	useTestTA(t)
	_, userA, _ := tokens(t)
	if w := request(t, http.MethodPut, testPath, userA, sampleSubs()); w.Code != http.StatusNoContent {
		t.Fatalf("PUT: status %d body %s, want 204", w.Code, w.Body.String())
	}
	if w := request(t, http.MethodGet, testPath, userA, nil); w.Code != http.StatusOK {
		t.Errorf("GET of the own new subscriber: status %d, want 200", w.Code)
	}
}

// PUT by GPSI used the GPSI as a SUPI and created a second subscriber.
func TestPutByGPSI(t *testing.T) {
	useTestTA(t)
	admin, _, _ := tokens(t)
	createFor(t, testSupi, "msisdn-0900000000", "A")
	in := sampleSubs()
	in.FlowRules = nil
	if w := request(t, http.MethodPut, "/api/subscriber/msisdn-0900000000/"+testPlmn, admin, in); w.Code != 204 {
		t.Fatalf("PUT by GPSI: status %d body %s, want 204", w.Code, w.Body.String())
	}
	list, err := TaListAllSubscribersIE(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("list = (%v, %v), want only the real subscriber", list, err)
	}
	out, err := TaGetSubscriber(context.Background(), testSupi, testPlmn)
	if err != nil || len(out.FlowRules) != 0 {
		t.Errorf("real subscriber not updated: %v, flow rules %v", err, out.FlowRules)
	}
	if w := request(t, http.MethodPut, "/api/subscriber/msisdn-0999999999/"+testPlmn, admin, in); w.Code != 404 {
		t.Errorf("PUT by unknown GPSI: status %d, want 404", w.Code)
	}
}

func TestPostSubscriber(t *testing.T) {
	admin, _, _ := tokens(t)
	post := func(t *testing.T, path string, gpsis []string) *httptest.ResponseRecorder {
		in := sampleSubs()
		in.AccessAndMobilitySubscriptionData.Gpsis = gpsis
		return request(t, http.MethodPost, path, admin, in)
	}
	t.Run("without GPSI", func(t *testing.T) {
		useTestTA(t)
		if w := post(t, testPath, nil); w.Code != http.StatusCreated {
			t.Errorf("status %d body %s, want 201", w.Code, w.Body.String())
		}
	})
	t.Run("ueId that is no IMSI", func(t *testing.T) {
		useTestTA(t)
		for _, id := range []string{"208930000000001", "msisdn-0900000000"} {
			if w := post(t, "/api/subscriber/"+id+"/"+testPlmn, nil); w.Code != http.StatusBadRequest {
				t.Errorf("%s: status %d, want 400", id, w.Code)
			}
		}
	})
	t.Run("several count the GPSI up", func(t *testing.T) {
		useTestTA(t)
		if w := post(t, testPath+"/3", []string{"extid-a@b.c", "msisdn-0900000009"}); w.Code != http.StatusCreated {
			t.Fatalf("status %d body %s, want 201", w.Code, w.Body.String())
		}
		for gpsi, want := range map[string]string{
			"msisdn-0900000009": "imsi-208930000000001",
			"msisdn-0900000010": "imsi-208930000000002",
			"msisdn-0900000011": "imsi-208930000000003",
		} {
			if supi, err := gpsiToSupi(context.Background(), gpsi); err != nil || supi != want {
				t.Errorf("%s -> (%q, %v), want %s", gpsi, supi, err, want)
			}
		}
	})
	t.Run("several without GPSI", func(t *testing.T) {
		useTestTA(t)
		if w := post(t, testPath+"/2", []string{"msisdn-"}); w.Code != http.StatusCreated {
			t.Errorf("status %d body %s, want 201", w.Code, w.Body.String())
		}
	})
}

// One subscriber whose owner locked the core out, or wrote its own format, broke the whole
// list, and the operator could not delete it.
func TestUnreadableSubscriberDoesNotBreakTheLists(t *testing.T) {
	const bad = "imsi-208930000000002"
	tests := map[string]func(mem *tastore.MemBackend, owner uint64){
		"no link": func(mem *tastore.MemBackend, owner uint64) {
			mem.Unlink(owner, schema.CatSubscriptionData)
			mem.Unlink(owner, schema.CatPolicyData)
		},
		"foreign format": func(mem *tastore.MemBackend, owner uint64) {
			mem.SetRaw(taconn.Location{Owner: owner, Category: schema.CatSubscriptionData, Key: "amData_" + testPlmn},
				[]byte("ue-data"))
		},
		"envelope with other JSON": func(mem *tastore.MemBackend, owner uint64) {
			mem.SetRaw(taconn.Location{Owner: owner, Category: schema.CatSubscriptionData, Key: "amData_" + testPlmn},
				[]byte(`{"tasdk":1,"d":[1]}`))
		},
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			mem, _ := useTestTA(t)
			admin, _, _ := tokens(t)
			ctx := context.Background()
			createFor(t, testSupi, "msisdn-0900000001", "A")
			createFor(t, bad, "msisdn-0900000002", "A")
			owner, err := ownerOf(ctx, bad)
			if err != nil {
				t.Fatal(err)
			}
			breakIt(mem, owner)

			list, err := TaListAllSubscribersIE(ctx)
			if err != nil || len(list) != 2 {
				t.Fatalf("list = (%v, %v), want both subscribers", list, err)
			}
			if list[1].UeId != bad || list[1].PlmnID != unreadablePlmn {
				t.Errorf("row = %+v, want it marked unreadable", list[1])
			}
			if _, err = TaSmDataOfOthers(ctx, "imsi-other"); err != nil {
				t.Errorf("static IP check: %v", err)
			}
			if _, err = TaChargingDocs(ctx, ChargingOnline); err != nil {
				t.Errorf("charging list: %v", err)
			}
			if w := request(t, http.MethodDelete, "/api/subscriber", admin, list[1:]); w.Code != http.StatusNoContent {
				t.Errorf("delete: status %d body %s, want 204", w.Code, w.Body.String())
			}
			if _, err = TaGetSubscriber(ctx, bad, testPlmn); !errors.Is(err, provision.ErrNotFound) {
				t.Errorf("after delete: %v, want ErrNotFound", err)
			}

			// A TA that is down still fails the list.
			mem.SetErr(taconn.ErrUnavailable)
			if _, err = TaListAllSubscribersIE(ctx); err == nil {
				t.Error("list hid a TA failure")
			}
		})
	}
}

// UDR advances the SQN in authSubs. Loading and saving the form must not reset it.
func TestEditKeepsLiveSQN(t *testing.T) {
	_, store := useTestTA(t)
	ctx := context.Background()
	createFor(t, testSupi, "msisdn-0900000000", "A")
	owner, err := ownerOf(ctx, testSupi)
	if err != nil {
		t.Fatal(err)
	}
	const live = "0000000000ff"
	key := tastore.Key{Owner: owner, Category: schema.CatSubscriptionData, Name: "auth"}
	if _, _, err = store.Update(ctx, key, "authSubs", func(cur []byte) ([]byte, error) {
		return bytes.Replace(cur, []byte("000000000023"), []byte(live), 1), nil
	}); err != nil {
		t.Fatal(err)
	}

	form, err := TaGetSubscriber(ctx, testSupi, testPlmn)
	if err != nil {
		t.Fatal(err)
	}
	if got := form.WebAuthenticationSubscription.SequenceNumber; got != live {
		t.Errorf("form shows SQN %s, want the live %s", got, live)
	}
	if err = TaSaveSubscriber(ctx, testSupi, testPlmn, form, false, ""); err != nil {
		t.Fatal(err)
	}
	b, err := store.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	var auth models.AuthenticationSubscription
	if err = json.Unmarshal(b, &auth); err != nil || auth.SequenceNumber.Sqn != live {
		t.Errorf("stored SQN after the edit = %+v (%v), want %s", auth.SequenceNumber, err, live)
	}
}

// PCF reads precedence and qosRef: a zero must be stored, not left out.
func TestFlowRuleKeepsZeros(t *testing.T) {
	b, err := json.Marshal(FlowRule{Filter: "1.1.1.1/32"})
	if err != nil || !strings.Contains(string(b), `"precedence":0`) || !strings.Contains(string(b), `"qosRef":0`) {
		t.Errorf("flow rule = %s (%v), want both zeros", b, err)
	}
}
