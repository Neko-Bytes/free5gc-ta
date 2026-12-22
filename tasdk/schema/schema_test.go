package schema

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The table must be internally consistent. This catches typos when someone adds a row.
func TestTableIsValid(t *testing.T) {
	seen := map[string]bool{}
	type place struct {
		owner OwnerKind
		cat   byte
		key   string
	}
	fixedKeys := map[place]string{}

	for _, r := range All() {
		if r.Coll == "" || r.Type == "" {
			t.Errorf("row %+v: Coll and Type must be set", r)
		}
		if seen[r.Coll] {
			t.Errorf("%s: listed twice", r.Coll)
		}
		seen[r.Coll] = true
		if r.Owner != OwnerSubscriber && r.Owner != OwnerCore {
			t.Errorf("%s: invalid owner %v", r.Coll, r.Owner)
		}
		if r.Category == CatDefault || r.Category == CatPhonebook {
			t.Errorf("%s: category %#02x is reserved", r.Coll, r.Category)
		}
		if len(r.Keys) == 0 {
			t.Errorf("%s: no key rules", r.Coll)
		}
		for i, k := range r.Keys {
			if k.Param == "" && i != len(r.Keys)-1 {
				t.Errorf("%s: a fixed key rule must be the last one", r.Coll)
			}
			if k.Param == "" {
				p := place{r.Owner, r.Category, k.Prefix}
				if other, dup := fixedKeys[p]; dup {
					t.Errorf("%s and %s share the fixed key %q in the same place", r.Coll, other, k.Prefix)
				}
				fixedKeys[p] = r.Coll
			}
		}
	}
}

func TestKey(t *testing.T) {
	cases := []struct {
		coll    string
		params  Params
		want    string
		wantErr error
	}{
		{"subscriptionData.authenticationData.authenticationSubscription", Params{"ueId": "imsi-1"}, "auth", nil},
		{"subscriptionData.provisionedData.amData", Params{"ueId": "imsi-1", "servingPlmnId": "20893"}, "amData_20893", nil},
		{"subscriptionData.provisionedData.amData", Params{"ueId": "imsi-1"}, "", ErrMissingParam},
		{"subscriptionData.contextData.smfRegistrations", Params{"pduSessionId": "5"}, "context_smf_5", nil},
		{"policyData.ues.smData", Params{"ueId": "imsi-1"}, "smPolicy", nil},
		{"policyData.ues.smData.usageMonData", Params{"ueId": "imsi-1", "usageMonId": "L1"}, "usageMon_L1", nil},
		{"policyData.bdtData", Params{"bdtReferenceId": "b1"}, "bdtData_b1", nil},
		{"applicationData.influenceData", Params{"influenceId": "inf-9"}, "inf-9", nil},
		{"no.such.collection", nil, "", ErrUnknownCollection},
	}
	for _, tc := range cases {
		t.Run(tc.coll+"/"+tc.want, func(t *testing.T) {
			r, err := Lookup(tc.coll)
			if err == nil {
				var key string
				key, err = r.Key(tc.params)
				if err == nil && key != tc.want {
					t.Fatalf("Key = %q, want %q", key, tc.want)
				}
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestListPrefix(t *testing.T) {
	r, _ := Lookup("subscriptionData.provisionedData.smData")
	if p, err := r.ListPrefix(Params{"servingPlmnId": "20893"}); err != nil || p != "smData_20893" {
		t.Errorf("smData ListPrefix = (%q, %v)", p, err)
	}
	if _, err := r.ListPrefix(Params{}); !errors.Is(err, ErrMissingParam) {
		t.Errorf("smData ListPrefix without plmn: error = %v, want ErrMissingParam", err)
	}

	r, _ = Lookup("subscriptionData.authenticationData.authenticationSubscription")
	if _, err := r.ListPrefix(nil); !errors.Is(err, ErrNotListable) {
		t.Errorf("auth ListPrefix: error = %v, want ErrNotListable", err)
	}
}

// Every list prefix must match the keys of its own collection, or "get many" would
// never return what "put" wrote.
func TestListPrefixMatchesKeys(t *testing.T) {
	params := Params{
		"ueId": "imsi-1", "servingPlmnId": "20893", "pduSessionId": "5",
		"usageMonId": "u1", "bdtReferenceId": "b1", "influenceId": "i1", "applicationId": "a1",
	}
	for _, r := range All() {
		if r.List == nil {
			continue
		}
		key, err := r.Key(params)
		if err != nil {
			t.Errorf("%s: Key: %v", r.Coll, err)
			continue
		}
		prefix, err := r.ListPrefix(params)
		if err != nil {
			t.Errorf("%s: ListPrefix: %v", r.Coll, err)
			continue
		}
		if !strings.HasPrefix(key, prefix) {
			t.Errorf("%s: key %q does not start with list prefix %q", r.Coll, key, prefix)
		}
	}
}

// notStored lists collection names that appear in UDR code but are never written to
// the database, with the reason.
var notStored = map[string]string{
	"applicationData.influenceData.subsToNotify": "kept in UDR memory (influence_data_subscriptions_collection.go)",
}

// This test reads UDR's source code (if it is next to tasdk, as in this workspace) and
// fails if UDR uses a collection that the table does not know. It is the alarm for
// "upstream free5gc added a route".
func TestCoversAllUDRCollections(t *testing.T) {
	udr := filepath.Join("..", "..", "NFs", "udr", "internal")
	if _, err := os.Stat(udr); err != nil {
		t.Skipf("UDR source not found at %s: %v", udr, err)
	}
	files, _ := filepath.Glob(filepath.Join(udr, "sbi", "*.go"))
	more, _ := filepath.Glob(filepath.Join(udr, "sbi", "processor", "*.go"))
	files = append(files, more...)
	files = append(files, filepath.Join(udr, "database", "database.go"))

	re := regexp.MustCompile(`"((?:subscriptionData|policyData|applicationData)\.[A-Za-z0-9.]+)"`)
	found := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			found[m[1]] = true
		}
	}
	if len(found) < 20 {
		t.Fatalf("found only %d collection names; the scan is probably broken", len(found))
	}
	for coll := range found {
		if _, skip := notStored[coll]; skip {
			continue
		}
		if _, err := Lookup(coll); err != nil {
			t.Errorf("UDR uses %q, but the schema table does not have it", coll)
		}
	}
}

func TestItemKey(t *testing.T) {
	r, err := Lookup("subscriptionData.provisionedData.smData")
	if err != nil {
		t.Fatal(err)
	}
	key, err := r.ItemKey(Params{"servingPlmnId": "20893"}, "1-010203")
	if err != nil || key != "smData_20893/1-010203" {
		t.Fatalf("ItemKey = (%q, %v), want smData_20893/1-010203", key, err)
	}
	if _, err := r.ItemKey(Params{"servingPlmnId": "20893"}, ""); !errors.Is(err, ErrMissingParam) {
		t.Errorf("empty item ID: error = %v, want ErrMissingParam", err)
	}
	auth, _ := Lookup("subscriptionData.authenticationData.authenticationSubscription")
	if _, err := auth.ItemKey(Params{}, "x"); !errors.Is(err, ErrNotListable) {
		t.Errorf("not listable: error = %v, want ErrNotListable", err)
	}
}

func TestInList(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{"smData_20893", true},            // old single record
		{"smData_20893/1-010203", true},   // item
		{"smData_208930/1-010203", false}, // another PLMN that starts with the same digits
		{"smData_2089", false},
		{"amData_20893", false},
	}
	for _, tt := range tests {
		if got := InList(tt.key, "smData_20893"); got != tt.want {
			t.Errorf("InList(%q) = %v, want %v", tt.key, got, tt.want)
		}
	}
}

func TestSubscriberCategories(t *testing.T) {
	got := SubscriberCategories()
	want := []byte{CatSubscriptionData, CatPolicyData}
	if string(got) != string(want) {
		t.Fatalf("SubscriberCategories = %v, want %v", got, want)
	}
}

func TestParamOf(t *testing.T) {
	am, _ := Lookup("subscriptionData.provisionedData.amData")
	tests := []struct {
		key    string
		want   string
		wantOK bool
	}{
		{"amData_20893", "20893", true},
		{"amData_", "", false},
		{"smData_20893", "", false},
		{"amData_20893/x", "", false},
	}
	for _, tt := range tests {
		if got, ok := am.ParamOf(tt.key); got != tt.want || ok != tt.wantOK {
			t.Errorf("ParamOf(%q) = (%q, %v), want (%q, %v)", tt.key, got, ok, tt.want, tt.wantOK)
		}
	}
	if p, ok := am.ParamPrefix(); p != "amData_" || !ok {
		t.Errorf("ParamPrefix = (%q, %v)", p, ok)
	}
	auth, _ := Lookup("subscriptionData.authenticationData.authenticationSubscription")
	if _, ok := auth.ParamOf("auth"); ok {
		t.Error("a fixed key has no parameter")
	}
	if _, ok := auth.ParamPrefix(); ok {
		t.Error("a fixed key has no parameter prefix")
	}
}
