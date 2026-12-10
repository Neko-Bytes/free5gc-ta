package test

import (
	"context"
	"strings"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"

	"github.com/free5gc/openapi/models"
)

// memTA is an in-memory TA that can create owners.
type memTA struct {
	*tastore.MemBackend
	next uint64
}

func (m *memTA) AddOwner(context.Context) (uint64, error) { m.next++; return m.next, nil }

// Run without starting the NFs: go test -run TestUeTaData . -args noinit
func TestUeTaData(t *testing.T) {
	ta := &memTA{MemBackend: tastore.NewMemBackend(), next: 100}
	store := tastore.New(ta)
	dir := directory.New(store, TaOwnerID, directory.Options{CacheTTL: -1})
	p := provision.New(ta, store, dir, provision.Options{})

	ue := NewRanUeContext("imsi-208930000007487", 1, 0, 0, models.AccessType__3_GPP_ACCESS)
	ue.AuthenticationSubs = GetEAPAKAPrimeAuthSubscription("k", "opc", "op")
	d, err := ueTaData(ue, "20893")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := p.Put(ctx, ue.Supi, d); err != nil {
		t.Fatalf("seed refused by provision: %v", err)
	}

	s, err := p.Lookup(ctx, ue.Supi)
	if err != nil {
		t.Fatal(err)
	}
	byPlmn := schema.Params{"servingPlmnId": "20893"}
	for _, c := range []struct {
		coll   string
		params schema.Params
	}{
		{"subscriptionData.authenticationData.authenticationSubscription", nil},
		{"subscriptionData.provisionedData.amData", byPlmn},
		{"subscriptionData.provisionedData.smfSelectionSubscriptionData", byPlmn},
		{"policyData.ues.amData", nil},
		{"policyData.ues.smData", nil},
	} {
		if _, err := s.Get(ctx, c.coll, c.params); err != nil {
			t.Errorf("%s: %v", c.coll, err)
		}
	}
	// The exact auth data, not a webconsole round trip: EAP-AKA' must survive.
	auth, err := s.Get(ctx, "subscriptionData.authenticationData.authenticationSubscription", nil)
	if err == nil && !strings.Contains(string(auth), string(models.AuthMethod_EAP_AKA_PRIME)) {
		t.Errorf("auth method lost: %s", auth)
	}
	items, err := s.Items(ctx, "subscriptionData.provisionedData.smData", byPlmn)
	if err != nil || len(items) != len(GetSessionManagementSubscriptionData()) {
		t.Errorf("smData items = %d (err %v), want one per slice", len(items), err)
	}

	// Delete, then seed again: the SUPI gets a new owner and is found again.
	if existed, err := p.Delete(ctx, ue.Supi); err != nil || !existed {
		t.Fatalf("delete: existed=%v err=%v", existed, err)
	}
	if _, err := p.Put(ctx, ue.Supi, d); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	if s2, err := p.Lookup(ctx, ue.Supi); err != nil || s2.Owner == s.Owner {
		t.Errorf("re-seed: owner %d -> %d (err %v), want a new owner", s.Owner, s2.Owner, err)
	}
}
