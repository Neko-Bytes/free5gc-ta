package test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

// The trust anchor the tests use: its legacy listener, as in config/udrcfg.yaml.
const (
	TaAddr    = "127.0.0.1:9000"
	TaOwnerID = 1
)

// taSeedTimeout limits connecting and seeding one UE.
const taSeedTimeout = 30 * time.Second

var taProv struct {
	once sync.Once
	p    *provision.Provisioner
	err  error
}

// trustAnchor connects once per test process.
// shortcut: the connection is never closed, it ends with the test process.
func trustAnchor() (*provision.Provisioner, error) {
	taProv.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), taSeedTimeout)
		defer cancel()
		conn, err := taconn.Dial(ctx, taconn.Config{Addr: TaAddr, Auth: taconn.LegacyAuth{OwnerID: TaOwnerID}})
		if err != nil {
			taProv.err = fmt.Errorf("connect to trust anchor %s: %w", TaAddr, err)
			return
		}
		store := tastore.New(conn)
		// Cache off: a deleted SUPI must not be found again by its old owner.
		dir := directory.New(store, conn.OwnerID(), directory.Options{CacheTTL: -1})
		taProv.p = provision.New(conn, store, dir, provision.Options{})
	})
	return taProv.p, taProv.err
}

// ueTaData builds the records the UDR serves for this UE. They are the same values
// InsertUeToMongoDB writes. Flow rules, QoS flows and charging data are not here:
// PCF and CHF read them from MongoDB directly, not through the UDR.
func ueTaData(ue *RanUeContext, servingPlmnId string) (provision.Data, error) {
	byPlmn := schema.Params{"servingPlmnId": servingPlmnId}
	var d provision.Data
	add := func(coll string, params schema.Params, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("%s: %w", coll, err)
		}
		d.Records = append(d.Records, provision.Record{Coll: coll, Params: params, Data: b})
		return nil
	}
	for _, r := range []struct {
		coll   string
		params schema.Params
		v      any
	}{
		{"subscriptionData.authenticationData.authenticationSubscription", nil, ue.AuthenticationSubs},
		{"subscriptionData.provisionedData.amData", byPlmn, GetAccessAndMobilitySubscriptionData()},
		{"subscriptionData.provisionedData.smfSelectionSubscriptionData", byPlmn, GetSmfSelectionSubscriptionData()},
		{"policyData.ues.amData", nil, GetAmPolicyData()},
		{"policyData.ues.smData", nil, GetSmPolicyData()},
	} {
		if err := add(r.coll, r.params, r.v); err != nil {
			return provision.Data{}, err
		}
	}

	// One smData item per slice, with the item ID the webconsole uses ("<sst>-<sd>").
	slices := provision.ItemSet{Coll: "subscriptionData.provisionedData.smData", Params: byPlmn,
		Items: map[string][]byte{}}
	for _, sm := range GetSessionManagementSubscriptionData() {
		if sm.SingleNssai == nil {
			return provision.Data{}, fmt.Errorf("smData without singleNssai")
		}
		id := fmt.Sprint(sm.SingleNssai.Sst)
		if sm.SingleNssai.Sd != "" {
			id += "-" + sm.SingleNssai.Sd
		}
		if _, dup := slices.Items[id]; dup {
			return provision.Data{}, fmt.Errorf("smData: two entries for slice %s", id)
		}
		b, err := json.Marshal(sm)
		if err != nil {
			return provision.Data{}, fmt.Errorf("smData: %w", err)
		}
		slices.Items[id] = b
	}
	d.Sets = append(d.Sets, slices)
	return d, nil
}

// InsertUeToTA provisions the UE in the trust anchor, where the UDR reads it.
// An existing subscriber is replaced (left over from an aborted run).
func InsertUeToTA(t *testing.T, ue *RanUeContext, servingPlmnId string) {
	t.Helper()
	p, err := trustAnchor()
	if err != nil {
		t.Fatalf("InsertUeToTA %s: %v", ue.Supi, err)
	}
	d, err := ueTaData(ue, servingPlmnId)
	if err != nil {
		t.Fatalf("InsertUeToTA %s: %v", ue.Supi, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), taSeedTimeout)
	defer cancel()
	if _, err := p.Put(ctx, ue.Supi, d); err != nil {
		t.Fatalf("InsertUeToTA %s: %v", ue.Supi, err)
	}
}

// DelUeFromTA deletes the UE from the trust anchor. A missing UE is not an error.
func DelUeFromTA(t *testing.T, ue *RanUeContext) {
	t.Helper()
	p, err := trustAnchor()
	if err != nil {
		t.Fatalf("DelUeFromTA %s: %v", ue.Supi, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), taSeedTimeout)
	defer cancel()
	if _, err := p.Delete(ctx, ue.Supi); err != nil {
		t.Fatalf("DelUeFromTA %s: %v", ue.Supi, err)
	}
}
