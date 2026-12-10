package test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"

	"github.com/free5gc/openapi/models"
	webui "github.com/free5gc/webconsole/backend/WebUI"
)

// memTA is an in-memory TA that can create owners.
type memTA struct {
	*tastore.MemBackend
	next uint64
}

func (m *memTA) AddOwner(context.Context) (uint64, error) { m.next++; return m.next, nil }

// TestUeTaData seeds a UE through the webconsole code path into an in-memory TA and
// reads it back with the keys the UDR uses.
// Run without starting the NFs: go test -run TestUeTaData . -args noinit
func TestUeTaData(t *testing.T) {
	ta := &memTA{MemBackend: tastore.NewMemBackend(), next: 100}
	store := tastore.New(ta)
	p := provision.New(ta, store, directory.New(store, TaOwnerID, directory.Options{CacheTTL: -1}), provision.Options{})
	webui.SetTrustAnchor(p)
	t.Cleanup(func() { webui.SetTrustAnchor(nil) })

	const plmn = "20893"
	ue := NewRanUeContext("imsi-208930000007487", 1, 0, 0, models.AccessType__3_GPP_ACCESS)
	ue.AuthenticationSubs = GetEAPAKAPrimeAuthSubscription("8baf473f2f8fd09487cccbd7097c6862",
		"8e27b6af0e692e750f32667a3b14605d", "")
	ctx := context.Background()
	if err := webui.TaSaveSubscriber(ctx, ue.Supi, plmn, ueSubsData(ue, plmn), false, ""); err != nil {
		t.Fatalf("seed: %v", err)
	}

	s, err := p.Lookup(ctx, ue.Supi)
	if err != nil {
		t.Fatal(err)
	}
	byPlmn := schema.Params{"servingPlmnId": plmn}
	for _, c := range []struct {
		coll   string
		params schema.Params
	}{
		{"subscriptionData.provisionedData.amData", byPlmn},
		{"subscriptionData.provisionedData.smfSelectionSubscriptionData", byPlmn},
		{"policyData.ues.amData", nil},
		{"policyData.ues.smData", nil},
	} {
		if _, err := s.Get(ctx, c.coll, c.params); err != nil {
			t.Errorf("%s: %v", c.coll, err)
		}
	}

	// UDM derives the keys from these fields: they must arrive unchanged (EAP-AKA' too).
	raw, err := s.Get(ctx, "subscriptionData.authenticationData.authenticationSubscription", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got models.AuthenticationSubscription
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := ue.AuthenticationSubs
	if got.AuthenticationMethod != want.AuthenticationMethod || got.EncPermanentKey != want.EncPermanentKey ||
		got.EncOpcKey != want.EncOpcKey || got.AuthenticationManagementField != want.AuthenticationManagementField ||
		got.SequenceNumber == nil || got.SequenceNumber.Sqn != want.SequenceNumber.Sqn {
		t.Errorf("auth subscription changed:\n got %+v\nwant %+v", got, want)
	}

	items, err := s.Items(ctx, "subscriptionData.provisionedData.smData", byPlmn)
	if err != nil || len(items) != len(GetSessionManagementSubscriptionData()) {
		t.Errorf("smData items = %d (err %v), want one per slice", len(items), err)
	}

	// Delete, then seed again: the SUPI gets a new owner and is found again.
	if err := webui.TaDeleteSubscriber(ctx, ue.Supi); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := p.Lookup(ctx, ue.Supi); err == nil {
		t.Fatal("subscriber still in the phonebook after delete")
	}
	if err := webui.TaSaveSubscriber(ctx, ue.Supi, plmn, ueSubsData(ue, plmn), false, ""); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	if s2, err := p.Lookup(ctx, ue.Supi); err != nil || s2.Owner == s.Owner {
		t.Errorf("re-seed: owner %d -> %d (err %v), want a new owner", s.Owner, s2.Owner, err)
	}
}
