package provision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

const (
	coreOwner = 1
	supi      = "imsi-208930000000001"
	authColl  = "subscriptionData.authenticationData.authenticationSubscription"
	amColl    = "subscriptionData.provisionedData.amData"
	smColl    = "subscriptionData.provisionedData.smData"
	plmn      = "20893"
)

// testTA is a fake TA: a MemBackend that also creates owners with home DIDs (Owners),
// records the order of writes and retired home DIDs, and can refuse the first writes to
// a new owner (the admin link is not ready).
type testTA struct {
	*tastore.MemBackend
	mu         sync.Mutex
	nextOwner  uint64
	denyFirst  int // refuse this many writes to each new owner
	denied     map[uint64]int
	writeOrder []string
	addErr     error
	failWrite  string // the write of this key fails and stores nothing
	retireErr  error  // Retire fails with it
	loseAnswer string // the write of this key is stored, but the caller gets a timeout
}

func newTestTA() *testTA {
	return &testTA{MemBackend: tastore.NewMemBackend(), nextOwner: 10, denied: map[uint64]int{}}
}

func (t *testTA) NewOwner(context.Context) (uint64, string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.addErr != nil {
		return 0, "", t.addErr
	}
	t.nextOwner++
	return t.nextOwner, homeDIDOf(t.nextOwner), nil
}

func (t *testTA) Retire(_ context.Context, homeDID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retireErr != nil {
		return t.retireErr
	}
	t.writeOrder = append(t.writeOrder, "retire "+homeDID)
	return nil
}

func homeDIDOf(owner uint64) string { return fmt.Sprintf("did:web:test:ue:%032x", owner) }

func (t *testTA) Write(ctx context.Context, l taconn.Location, value []byte) error {
	t.mu.Lock()
	if l.Owner != coreOwner && t.denied[l.Owner] < t.denyFirst {
		t.denied[l.Owner]++
		t.mu.Unlock()
		return fmt.Errorf("fake: %w", taconn.ErrDenied)
	}
	if t.failWrite != "" && l.Key == t.failWrite {
		t.mu.Unlock()
		return fmt.Errorf("fake: %w", taconn.ErrUnavailable)
	}
	t.writeOrder = append(t.writeOrder, fmt.Sprintf("%d/%#02x/%s", l.Owner, l.Category, l.Key))
	lost := t.loseAnswer != "" && l.Key == t.loseAnswer
	t.mu.Unlock()
	if err := t.MemBackend.Write(ctx, l, value); err != nil || !lost {
		return err
	}
	return fmt.Errorf("fake: answer lost: %w", taconn.ErrUnavailable)
}

// Read is refused like Write until the link is there, as at the TA.
func (t *testTA) Read(ctx context.Context, l taconn.Location) ([]byte, error) {
	t.mu.Lock()
	if l.Owner != coreOwner && t.denied[l.Owner] < t.denyFirst {
		t.denied[l.Owner]++
		t.mu.Unlock()
		return nil, fmt.Errorf("fake: %w", taconn.ErrDenied)
	}
	t.mu.Unlock()
	return t.MemBackend.Read(ctx, l)
}

func (t *testTA) order() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.writeOrder...)
}

func newTest(t *testing.T) (*Provisioner, *testTA, *tastore.Store) {
	t.Helper()
	ta := newTestTA()
	store := tastore.New(ta)
	dir := directory.New(store, coreOwner, directory.Options{CacheTTL: -1})
	return New(ta, store, dir, Options{LinkWait: time.Second, retryEvery: time.Millisecond}), ta, store
}

func sample() Data {
	return Data{
		Records: []Record{
			{Coll: authColl, Data: []byte(`{"authenticationMethod":"5G_AKA"}`)},
			{Coll: amColl, Params: schema.Params{"servingPlmnId": plmn}, Data: []byte(`{"gpsis":["msisdn-1"]}`)},
		},
		Sets: []ItemSet{{Coll: smColl, Params: schema.Params{"servingPlmnId": plmn}, Items: map[string][]byte{
			"1-010203": []byte(`{"singleNssai":{"sst":1,"sd":"010203"}}`),
			"1-112233": []byte(`{"singleNssai":{"sst":1,"sd":"112233"}}`),
		}}},
	}
}

func TestCreateWritesDataThenPhonebook(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()

	s, err := p.Create(ctx, supi, sample())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"11/0x03/auth",
		"11/0x03/amData_20893",
		"11/0x03/smData_20893/1-010203",
		"11/0x03/smData_20893/1-112233",
		"1/0x10/ue-map/" + supi, // the phonebook entry comes last
	}
	if got := ta.order(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("write order\n got %v\nwant %v", got, want)
	}

	got, err := p.Lookup(ctx, supi)
	if err != nil || got.Owner != s.Owner || s.Owner != 11 {
		t.Fatalf("Lookup = (%+v, %v), want owner 11", got, err)
	}
	am, err := got.Get(ctx, amColl, schema.Params{"servingPlmnId": plmn})
	if err != nil || string(am) != `{"gpsis":["msisdn-1"]}` {
		t.Fatalf("Get amData = (%s, %v)", am, err)
	}
	items, err := got.Items(ctx, smColl, schema.Params{"servingPlmnId": plmn})
	if err != nil || len(items) != 2 || items["1-112233"] == nil {
		t.Fatalf("Items = (%v, %v), want 2 slices", items, err)
	}
}

func TestCreateTwiceIsRefusedWithoutNewOwner(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	if _, err := p.Create(ctx, supi, sample()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Create(ctx, supi, sample()); !errors.Is(err, ErrExists) {
		t.Fatalf("second Create error = %v, want ErrExists", err)
	}
	if ta.nextOwner != 11 {
		t.Errorf("a duplicate created owner %d; owners cost a permanent TA entry", ta.nextOwner)
	}
}

func TestCreateWaitsForAdminLink(t *testing.T) {
	p, ta, _ := newTest(t)
	ta.denyFirst = 3 // the first 3 writes to the new owner are refused
	if _, err := p.Create(context.Background(), supi, sample()); err != nil {
		t.Fatalf("Create should retry refused writes: %v", err)
	}
}

// An empty item set writes nothing, so only its List meets the missing link.
func TestCreateWaitsForTheLinkBeforeListing(t *testing.T) {
	p, ta, _ := newTest(t)
	ta.denyFirst = 3
	d := Data{Sets: []ItemSet{{Coll: smColl, Params: schema.Params{"servingPlmnId": plmn}, Items: map[string][]byte{}}}}
	if _, err := p.Create(context.Background(), supi, d); err != nil {
		t.Fatalf("Create should wait for the link before it lists: %v", err)
	}
}

func TestCreateGivesUpAndRegistersNothing(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	ta.denyFirst = 1 << 30 // never ready
	p.linkWait = 20 * time.Millisecond
	const gpsi = "msisdn-0900000001"

	_, err := p.Create(ctx, supi, withGPSI(gpsi))
	if !errors.Is(err, taconn.ErrDenied) {
		t.Fatalf("error = %v, want ErrDenied", err)
	}
	if _, err := p.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
		t.Fatalf("subscriber must not be visible after a failed Create, Lookup error = %v", err)
	}
	// Nothing may point at the unused owner: no GPSI entry, no published home DID.
	if got, err := p.dir.LookupGPSI(ctx, gpsi); !errors.Is(err, ErrNotFound) {
		t.Errorf("GPSI index after a failed Create -> %q, %v; want not found", got, err)
	}
	if order := ta.order(); !slices.Contains(order, "retire "+homeDIDOf(ta.nextOwner)) {
		t.Errorf("home DID of the unused owner not retired: %v", order)
	}
	ta.denyFirst = 0
	if _, err := p.Create(ctx, "imsi-other", withGPSI(gpsi)); err != nil {
		t.Errorf("another SUPI cannot take the GPSI: %v", err)
	}
}

func TestBadDataWritesNothing(t *testing.T) {
	tests := map[string]Data{
		"unknown collection": {Records: []Record{{Coll: "nope", Data: []byte(`{}`)}}},
		"missing param":      {Records: []Record{{Coll: amColl, Data: []byte(`{}`)}}},
		"invalid JSON":       {Records: []Record{{Coll: authColl, Data: []byte(`{`)}}},
		"core data":          {Records: []Record{{Coll: "applicationData.pfds", Params: schema.Params{"applicationId": "a"}, Data: []byte(`{}`)}}},
		"empty item ID":      {Sets: []ItemSet{{Coll: smColl, Params: schema.Params{"servingPlmnId": plmn}, Items: map[string][]byte{"": []byte(`{}`)}}}},
		"not listable":       {Sets: []ItemSet{{Coll: authColl}}},
	}
	for name, d := range tests {
		t.Run(name, func(t *testing.T) {
			p, ta, _ := newTest(t)
			if _, err := p.Create(context.Background(), supi, d); !errors.Is(err, ErrBadData) {
				t.Fatalf("error = %v, want ErrBadData", err)
			}
			if ta.nextOwner != 10 || ta.Writes() != 0 {
				t.Fatalf("bad data must be refused before AddOwner and writes (owner %d, writes %d)",
					ta.nextOwner, ta.Writes())
			}
		})
	}
}

func TestAddOwnerError(t *testing.T) {
	p, ta, _ := newTest(t)
	ta.addErr = fmt.Errorf("fake: %w", taconn.ErrUnavailable)
	if _, err := p.Create(context.Background(), supi, sample()); !errors.Is(err, taconn.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}

func TestPutReplacesItemSetAndKeepsOtherRecords(t *testing.T) {
	p, _, store := newTest(t)
	ctx := context.Background()
	s, err := p.Create(ctx, supi, sample())
	if err != nil {
		t.Fatal(err)
	}
	// Data the UDR wrote at runtime, and an old single smData record from before items.
	runtime := tastore.Key{Owner: s.Owner, Category: schema.CatSubscriptionData, Name: "authStatus"}
	if _, err := store.Put(ctx, runtime, "authStatus", []byte(`{"success":true}`)); err != nil {
		t.Fatal(err)
	}
	old := tastore.Key{Owner: s.Owner, Category: schema.CatSubscriptionData, Name: "smData_20893"}
	if _, err := store.Put(ctx, old, "smData", []byte(`{"old":true}`)); err != nil {
		t.Fatal(err)
	}
	// Another PLMN whose ID starts with the same digits must not be touched.
	other := tastore.Key{Owner: s.Owner, Category: schema.CatSubscriptionData, Name: "smData_208930/1-010203"}
	if _, err := store.Put(ctx, other, "smData", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}

	d := Data{Sets: []ItemSet{{Coll: smColl, Params: schema.Params{"servingPlmnId": plmn},
		Items: map[string][]byte{"1-112233": []byte(`{"new":true}`)}}}}
	created, err := p.Put(ctx, supi, d)
	if err != nil || created {
		t.Fatalf("Put = (%v, %v), want (false, nil)", created, err)
	}

	items, err := s.Items(ctx, smColl, schema.Params{"servingPlmnId": plmn})
	if err != nil || len(items) != 1 || string(items["1-112233"]) != `{"new":true}` {
		t.Fatalf("Items after Put = %v, %v; want only the new slice", items, err)
	}
	for _, k := range []tastore.Key{runtime, other} {
		if _, err := store.Get(ctx, k); err != nil {
			t.Errorf("%s must stay: %v", k, err)
		}
	}
	if _, err := s.Get(ctx, authColl, nil); err != nil {
		t.Errorf("records not named in Put must stay: %v", err)
	}
}

func TestPutCreatesMissingSubscriber(t *testing.T) {
	p, _, _ := newTest(t)
	created, err := p.Put(context.Background(), supi, sample())
	if err != nil || !created {
		t.Fatalf("Put = (%v, %v), want (true, nil)", created, err)
	}
}

func TestDeleteClearsDataThenPhonebook(t *testing.T) {
	p, ta, store := newTest(t)
	ctx := context.Background()
	s, err := p.Create(ctx, supi, sample())
	if err != nil {
		t.Fatal(err)
	}
	policy := tastore.Key{Owner: s.Owner, Category: schema.CatPolicyData, Name: "amPolicy"}
	if _, err := store.Put(ctx, policy, "amPolicy", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.Lookup(ctx, supi); got.homeDID != homeDIDOf(s.Owner) {
		t.Fatalf("phonebook home DID = %q, want %q", got.homeDID, homeDIDOf(s.Owner))
	}
	before := len(ta.order())

	existed, err := p.Delete(ctx, supi)
	if err != nil || !existed {
		t.Fatalf("Delete = (%v, %v), want (true, nil)", existed, err)
	}
	order := ta.order()[before:]
	if last := order[len(order)-1]; last != "1/0x10/ue-map/"+supi {
		t.Fatalf("last write = %s, want the phonebook entry (all writes: %v)", last, order)
	}
	if got, want := order[len(order)-2], "retire "+homeDIDOf(s.Owner); got != want {
		t.Errorf("before the phonebook: %s, want %s (the home DID is deleted after the data)", got, want)
	}
	if len(order) != 7 { // auth, amData, 2 slices, amPolicy, retire, phonebook
		t.Errorf("delete made %d steps, want 7: %v", len(order), order)
	}
	// D42: a delete writes an empty value, as the TA documents it.
	if raw, err := ta.Read(ctx, taconn.Location{Owner: s.Owner, Category: policy.Category, Key: policy.Name}); err != nil || len(raw) != 0 {
		t.Errorf("stored value after delete = %q, %v; want empty", raw, err)
	}
	if _, err := p.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
		t.Errorf("Lookup after Delete error = %v, want ErrNotFound", err)
	}
	for _, cat := range schema.SubscriberCategories() {
		if left, _ := store.List(ctx, s.Owner, cat, ""); len(left) != 0 {
			t.Errorf("category %#02x still has %v", cat, left)
		}
	}

	existed, err = p.Delete(ctx, supi)
	if err != nil || existed {
		t.Fatalf("second Delete = (%v, %v), want (false, nil)", existed, err)
	}
}

// The DID service is down: the data is gone, but the tenant's users must still see the
// subscriber, and a retry must finish the delete.
func TestDeleteRetryAfterFailedRetire(t *testing.T) {
	p, ta, store := newTest(t)
	ctx := context.Background()
	d := sample()
	d.Records = append(d.Records, Record{Coll: tenantColl, Data: []byte(`{"tenantId":"A"}`)})
	s, err := p.Create(ctx, supi, d)
	if err != nil {
		t.Fatal(err)
	}
	ta.retireErr = errors.New("fake: DID service down")
	if _, err := p.Delete(ctx, supi); !errors.Is(err, ta.retireErr) {
		t.Fatalf("Delete error = %v, want the DID service error", err)
	}
	left, err := store.List(ctx, s.Owner, schema.CatSubscriptionData, "")
	if err != nil || len(left) != 1 || left["tenant"] == nil {
		t.Errorf("left after the failed delete = %v (%v), want only the tenant record", left, err)
	}

	ta.retireErr = nil
	if existed, err := p.Delete(ctx, supi); err != nil || !existed {
		t.Fatalf("second Delete = (%v, %v), want (true, nil)", existed, err)
	}
	if left, _ := store.List(ctx, s.Owner, schema.CatSubscriptionData, ""); len(left) != 0 {
		t.Errorf("left after the delete = %v, want nothing", left)
	}
	if _, err := p.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
		t.Errorf("Lookup after Delete: %v, want ErrNotFound", err)
	}
}

func TestDeleteWithUnreadableIdentity(t *testing.T) {
	tests := map[string]func(ta *testTA, owner uint64){
		"no link to the category": func(ta *testTA, owner uint64) { ta.Unlink(owner, schema.CatSubscriptionData) },
		"foreign format": func(ta *testTA, owner uint64) {
			ta.SetRaw(taconn.Location{Owner: owner, Category: schema.CatSubscriptionData, Key: "identityData"}, []byte("x"))
		},
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			p, ta, _ := newTest(t)
			ctx := context.Background()
			const gpsi = "msisdn-0900000001"
			s, err := p.Create(ctx, supi, withGPSI(gpsi))
			if err != nil {
				t.Fatal(err)
			}
			breakIt(ta, s.Owner)
			if existed, err := p.Delete(ctx, supi); err != nil || !existed {
				t.Fatalf("Delete = (%v, %v), want (true, nil)", existed, err)
			}
			if _, err := p.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
				t.Errorf("Lookup after Delete: %v, want ErrNotFound", err)
			}
			if _, err := p.dir.LookupGPSI(ctx, gpsi); !errors.Is(err, ErrNotFound) {
				t.Errorf("GPSI still in the index: %v", err)
			}
		})
	}
}

// The TA stored the phonebook entry, but the answer was lost: the subscriber is live, so
// Create must not retire its home DID.
func TestCreateRegisterAnswerLost(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	const gpsi = "msisdn-0900000001"
	ta.loseAnswer = schema.PhonebookKey(supi)
	if _, err := p.Create(ctx, supi, withGPSI(gpsi)); err != nil {
		t.Fatalf("Create: %v, want success (the entry is in the TA)", err)
	}
	for _, step := range ta.order() {
		if strings.HasPrefix(step, "retire") {
			t.Errorf("home DID of a live subscriber retired")
		}
	}
	if got := lookupGPSI(t, p, gpsi); got != supi {
		t.Errorf("GPSI -> %q, want the subscriber", got)
	}
}

func TestDeleteValuesTasdkDidNotWrite(t *testing.T) {
	tests := map[string]struct {
		unlink      bool // the owner withdrew the core's link to the category
		wantEmptied bool
	}{
		// A UE that took over its owner may write its own format into its categories.
		"foreign value is emptied": {wantEmptied: true},
		// The core can neither read nor empty it; Delete still ends the subscription.
		"category without link is skipped": {unlink: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			p, ta, _ := newTest(t)
			ctx := context.Background()
			s, err := p.Create(ctx, supi, sample())
			if err != nil {
				t.Fatal(err)
			}
			foreign := taconn.Location{Owner: s.Owner, Category: schema.CatPolicyData, Key: "ue-own"}
			ta.SetRaw(foreign, []byte("ue-data"))
			if tc.unlink {
				ta.Unlink(s.Owner, schema.CatPolicyData)
			}

			if existed, err := p.Delete(ctx, supi); err != nil || !existed {
				t.Fatalf("Delete = (%v, %v), want (true, nil)", existed, err)
			}
			if _, err := p.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
				t.Errorf("Lookup after Delete error = %v, want ErrNotFound", err)
			}
			order := ta.order()
			if got := order[len(order)-2]; got != "retire "+homeDIDOf(s.Owner) {
				t.Errorf("step before the phonebook = %s, want the retired home DID", got)
			}
			emptied := slices.Contains(order, fmt.Sprintf("%d/%#02x/ue-own", s.Owner, schema.CatPolicyData))
			if emptied != tc.wantEmptied {
				t.Errorf("foreign value emptied = %v, want %v (writes: %v)", emptied, tc.wantEmptied, order)
			}
		})
	}
}

func TestDeleteReportsTAError(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	if _, err := p.Create(ctx, supi, sample()); err != nil {
		t.Fatal(err)
	}
	ta.SetErr(fmt.Errorf("fake: %w", taconn.ErrUnavailable))
	if _, err := p.Delete(ctx, supi); !errors.Is(err, taconn.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}

func TestList(t *testing.T) {
	p, _, _ := newTest(t)
	ctx := context.Background()
	for _, s := range []string{"imsi-2", "imsi-1"} {
		if _, err := p.Create(ctx, s, sample()); err != nil {
			t.Fatal(err)
		}
	}
	list, err := p.List(ctx)
	if err != nil || len(list) != 2 || list[0].SUPI != "imsi-1" {
		t.Fatalf("List = (%+v, %v), want 2 sorted entries", list, err)
	}
}

func TestEach(t *testing.T) {
	p, _, _ := newTest(t)
	ctx := context.Background()
	d := sample()
	d.Records = append(d.Records, Record{Coll: amColl, Params: schema.Params{"servingPlmnId": "00101"}, Data: []byte(`{}`)})
	s, err := p.Create(ctx, supi, d)
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.Each(ctx, amColl)
	if err != nil || len(all) != 2 || all["20893"] == nil || all["00101"] == nil {
		t.Fatalf("Each = (%v, %v), want amData of 2 PLMNs", all, err)
	}
	if _, err := s.Each(ctx, authColl); !errors.Is(err, ErrBadData) {
		t.Errorf("Each on a fixed key: error = %v, want ErrBadData", err)
	}
}

// Two creates of one SUPI at the same time (e.g. a double click) must not both add an
// owner: the loser's owner, with the subscriber's keys in it, could never be deleted.
func TestParallelCreatesAndPutsOfOneSUPIAddOneOwner(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for i := range 20 {
		wg.Go(func() {
			var ok bool
			if i%2 == 0 {
				_, err := p.Create(ctx, supi, sample())
				if err != nil && !errors.Is(err, ErrExists) {
					t.Errorf("Create: %v", err)
				}
				ok = err == nil
			} else {
				c, err := p.Put(ctx, supi, sample())
				if err != nil {
					t.Errorf("Put: %v", err)
				}
				ok = c
			}
			if ok {
				mu.Lock()
				created++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	ta.mu.Lock()
	owners := ta.nextOwner - 10
	ta.mu.Unlock()
	if owners != 1 || created != 1 {
		t.Errorf("owners added = %d, creates that won = %d; want 1 and 1", owners, created)
	}
	if p.bySUPI.Size() != 0 {
		t.Errorf("%d SUPI locks left after all calls returned", p.bySUPI.Size())
	}
}

func TestErrorsDoNotContainTheSUPI(t *testing.T) {
	ctx := context.Background()
	t.Run("create", func(t *testing.T) {
		p, ta, _ := newTest(t)
		ta.addErr = fmt.Errorf("simulated: %w", taconn.ErrUnavailable)
		_, err := p.Create(ctx, supi, sample())
		if err == nil || strings.Contains(err.Error(), supi) {
			t.Errorf("error = %v, want an error without the SUPI", err)
		}
	})
	t.Run("delete", func(t *testing.T) {
		p, ta, _ := newTest(t)
		ta.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))
		_, err := p.Delete(ctx, supi)
		if err == nil || strings.Contains(err.Error(), supi) || !errors.Is(err, taconn.ErrUnavailable) {
			t.Errorf("error = %v, want ErrUnavailable without the SUPI", err)
		}
	})
}

// A SUPI that the phonebook would refuse is refused before AddOwner: otherwise the
// owner, with the keys written into it, would stay in the TA unreferenced.
func TestInvalidSUPIAddsNoOwner(t *testing.T) {
	for name, s := range map[string]string{
		"empty":    "",
		"spaces":   " imsi-1 ",
		"too long": "imsi-" + strings.Repeat("1", maxSUPILen),
	} {
		t.Run(name, func(t *testing.T) {
			p, ta, _ := newTest(t)
			_, err := p.Put(context.Background(), s, sample())
			if !errors.Is(err, ErrBadData) {
				t.Fatalf("Put error = %v, want ErrBadData", err)
			}
			if ta.nextOwner != 10 || ta.Writes() != 0 {
				t.Errorf("owner added (%d) or writes done (%d) for an invalid SUPI", ta.nextOwner, ta.Writes())
			}
		})
	}
}
