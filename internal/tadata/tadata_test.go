package tadata

import (
	"context"
	"errors"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/policydata"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

const (
	supi  = "imsi-208930000000001"
	owner = uint64(7)
)

// useTestTA connects tadata to an in-memory TA with one subscriber and its lists,
// as the webconsole stores them.
func useTestTA(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	store := tastore.New(tastore.NewMemBackend())
	dir := directory.New(store, 1, directory.Options{CacheTTL: -1})
	if err := dir.Register(ctx, supi, directory.Entry{OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	put := func(coll, list string) {
		res, err := schema.Lookup(coll)
		if err != nil {
			t.Fatal(err)
		}
		key, err := res.Key(schema.Params{"servingPlmnId": "20893"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Put(ctx, tastore.Key{Owner: owner, Category: res.Category, Name: key}, res.Type,
			[]byte(list)); err != nil {
			t.Fatal(err)
		}
	}
	put(string(policydata.FlowRules),
		`[{"filter":"1.1.1.1/32","precedence":128,"snssai":"01010203","dnn":"internet","qosRef":1}]`)
	put(string(policydata.QosFlows), `[{"snssai":"01010203","dnn":"internet","qosRef":1,"5qi":8,"mbrUL":"208 Mbps"}]`)
	put(string(policydata.Charging), `[
		{"snssai":"01010203","dnn":"","filter":"","chargingMethod":"Online","quota":"100000","unitCost":"1"},
		{"snssai":"01010203","dnn":"internet","filter":"1.1.1.1/32","chargingMethod":"Offline","quota":"5","unitCost":"2"}]`)
	current.Store(&state{reader: policydata.NewReader(store, dir)})
	t.Cleanup(func() { current.Store(nil) })
}

// The documents have the fields and types smpolicy.go reads (e.g. precedence and 5qi
// as float64, as mongoapi returned them).
func TestReadsForSmPolicy(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()

	qos, err := QosFlows(ctx, supi, "01010203", "internet")
	if err != nil || len(qos) != 1 || qos[0]["5qi"] != float64(8) || qos[0]["mbrUL"] != "208 Mbps" {
		t.Fatalf("QosFlows = (%v, %v)", qos, err)
	}
	rules, err := FlowRules(ctx, supi, "01010203", "Internet") // case ignored, as with collation strength 2
	if err != nil || len(rules) != 1 || rules[0]["precedence"] != float64(128) || rules[0]["filter"] != "1.1.1.1/32" {
		t.Fatalf("FlowRules = (%v, %v)", rules, err)
	}

	slice, err := ChargingData(ctx, supi, "01010203", "", "")
	if err != nil || slice["chargingMethod"] != "Online" || slice["ueId"] != supi || slice["servingPlmnId"] != "20893" {
		t.Fatalf("slice-level ChargingData = (%v, %v)", slice, err)
	}
	flow, err := ChargingData(ctx, supi, "01010203", "internet", "1.1.1.1/32")
	if err != nil || flow["quota"] != "0" { // offline: quota cleared, as the webconsole wrote it to MongoDB
		t.Fatalf("flow-level ChargingData = (%v, %v)", flow, err)
	}
	none, err := ChargingData(ctx, supi, "01112233", "", "")
	if err != nil || none != nil {
		t.Errorf("no charging data = (%v, %v), want (nil, nil) like RestfulAPIGetOne", none, err)
	}
	if got, err := QosFlows(ctx, "imsi-999", "01010203", "internet"); err != nil || len(got) != 0 {
		t.Errorf("unknown subscriber = (%v, %v), want no docs", got, err)
	}
}

func TestNotConnected(t *testing.T) {
	current.Store(nil)
	if _, err := FlowRules(context.Background(), supi, "01010203", "internet"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("error = %v, want ErrNotConnected", err)
	}
	if err := Close(); err != nil {
		t.Errorf("Close without a connection: %v", err)
	}
}
