package policydata

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

const (
	supi  = "imsi-208930000000001"
	owner = uint64(7)
)

func newTestReader(t *testing.T) (*Reader, *tastore.Store, *tastore.MemBackend) {
	t.Helper()
	b := tastore.NewMemBackend()
	store := tastore.New(b)
	dir := directory.New(store, 1, directory.Options{CacheTTL: -1})
	if err := dir.Register(context.Background(), supi, directory.Entry{OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	return NewReader(store, dir), store, b
}

func putList(t *testing.T, store *tastore.Store, kind Kind, plmn, list string) {
	t.Helper()
	res, err := schema.Lookup(string(kind))
	if err != nil {
		t.Fatal(err)
	}
	key, err := res.Key(schema.Params{"servingPlmnId": plmn})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(context.Background(), tastore.Key{Owner: owner, Category: res.Category, Name: key},
		res.Type, []byte(list)); err != nil {
		t.Fatal(err)
	}
}

func TestChargingShapeAsWebconsoleWroteIt(t *testing.T) {
	list := `[
		{"snssai":"01010203","dnn":"","filter":"","chargingMethod":"Online","quota":"100000","unitCost":"1","qosRef":1},
		{"snssai":"01010203","dnn":"internet","filter":"","chargingMethod":"Offline","quota":"5","unitCost":"1"},
		{"snssai":"01010203","dnn":"internet","filter":"1.1.1.1/32","chargingMethod":"Online","quota":"7","unitCost":"2"}
	]`
	docs, err := Docs(Charging, supi, "20893", []byte(list))
	if err != nil {
		t.Fatal(err)
	}
	want := []Doc{
		{"snssai": "01010203", "dnn": "", "filter": "", "chargingMethod": "Online", "quota": "100000",
			"unitCost": "1", "qosRef": float64(1), "ueId": supi, "servingPlmnId": "20893"},
		// dnn without filter is slice-level: dnn cleared; offline: quota "0".
		{"snssai": "01010203", "dnn": "", "filter": "", "chargingMethod": "Offline", "quota": "0",
			"unitCost": "1", "ueId": supi, "servingPlmnId": "20893"},
		{"snssai": "01010203", "dnn": "internet", "filter": "1.1.1.1/32", "chargingMethod": "Online", "quota": "7",
			"unitCost": "2", "ueId": supi, "servingPlmnId": "20893"},
	}
	if !reflect.DeepEqual(docs, want) {
		t.Errorf("docs =\n%v\nwant\n%v", docs, want)
	}
}

func TestReadAllPLMNsAndMatch(t *testing.T) {
	r, store, _ := newTestReader(t)
	ctx := context.Background()
	putList(t, store, FlowRules, "20893", `[{"filter":"1.1.1.1/32","precedence":128,"snssai":"01010203","dnn":"internet","qosRef":1}]`)
	putList(t, store, FlowRules, "20894", `[{"filter":"2.2.2.2/32","precedence":127,"snssai":"01112233","dnn":"internet","qosRef":2}]`)

	docs, err := r.Read(ctx, FlowRules, supi)
	if err != nil || len(docs) != 2 {
		t.Fatalf("Read = (%v, %v), want 2 docs", docs, err)
	}
	if docs[0]["servingPlmnId"] != "20893" || docs[0]["precedence"] != float64(128) {
		t.Errorf("first doc = %v, want PLMN 20893 first with precedence as float64 (as mongoapi gave it)", docs[0])
	}
	// Case is ignored (collation strength 2); a missing field never matches.
	got := Match(docs, map[string]string{"snssai": "01010203", "dnn": "INTERNET"})
	if len(got) != 1 || got[0]["filter"] != "1.1.1.1/32" {
		t.Errorf("Match = %v", got)
	}
	if got := Match(docs, map[string]string{"nope": ""}); len(got) != 0 {
		t.Errorf("missing field matched: %v", got)
	}
}

func TestUnknownSubscriberHasNoDocs(t *testing.T) {
	r, _, _ := newTestReader(t)
	docs, err := r.Read(context.Background(), QosFlows, "imsi-999")
	if err != nil || len(docs) != 0 {
		t.Errorf("Read = (%v, %v), want no docs and no error", docs, err)
	}
}

func TestTAErrorIsReturned(t *testing.T) {
	r, _, b := newTestReader(t)
	b.SetErr(taconn.ErrUnavailable)
	if _, err := r.Read(context.Background(), Charging, supi); !errors.Is(err, taconn.ErrUnavailable) {
		t.Errorf("Read error = %v, want ErrUnavailable", err)
	}
}
