// Package provision adds, replaces and deletes whole subscribers in the TA.
//
// It is the only place that creates TA owners for subscribers. The webconsole uses it;
// the UDR does not (it only reads and updates data of existing subscribers).
//
// The order of the steps matters, because the TA has no transactions:
//
//	Create: AddOwner -> write all data -> phonebook entry LAST.
//	        The subscriber becomes visible to the UDR only when its data is complete.
//	        If a step fails, the new owner stays in the TA without a phonebook entry:
//	        invisible, but not reusable (the TA cannot delete owners).
//	Delete: clear all data -> phonebook entry LAST (same order as the TA guide, step 2).
//	        If a step fails, the entry still points to the owner, so a retry can finish.
//
// Every error is returned. The caller (an HTTP handler) must report it to the user.
package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/internal/keylock"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

var (
	// ErrNotFound: the subscriber (or a record) does not exist.
	// Same value as directory.ErrNotFound and tastore.ErrNotFound.
	ErrNotFound = directory.ErrNotFound
	// ErrExists: Create found the subscriber in the phonebook already.
	ErrExists = directory.ErrExists
	// ErrBadData: the Data given to Create or Put cannot be written (unknown
	// collection, missing key parameter, not subscriber data, invalid JSON).
	// Nothing is written in that case.
	ErrBadData = errors.New("provision: bad data")
)

// DefaultLinkWait is how long Create retries refused writes after AddOwner. The TA
// builds the admin's links to a new owner in the background (TA guide, step 2).
// Measured on the Docker TA: the link was usable after 1 ms.
const DefaultLinkWait = 5 * time.Second

// Record is one value of a subscriber, e.g. the amData for one PLMN.
type Record struct {
	Coll   string        // schema collection, e.g. "subscriptionData.provisionedData.amData"
	Params schema.Params // key parameters, e.g. {"servingPlmnId": "20893"}
	Data   []byte        // JSON
}

// ItemSet is the complete set of items of one list, e.g. one smData record per
// network slice. Put replaces the whole set: items that are not in Items are deleted.
// An empty Items deletes all items of the list.
type ItemSet struct {
	Coll   string
	Params schema.Params
	Items  map[string][]byte // item ID (e.g. "1-010203") -> JSON
}

// Data is everything Create or Put writes for one subscriber.
type Data struct {
	Records []Record
	Sets    []ItemSet
}

// OwnerAdder creates TA owners. *taconn.Conn implements it.
type OwnerAdder interface {
	AddOwner(ctx context.Context) (uint64, error)
}

var _ OwnerAdder = (*taconn.Conn)(nil)

// Options tune a Provisioner. The zero value is fine.
type Options struct {
	// LinkWait: see DefaultLinkWait. 0 means DefaultLinkWait.
	LinkWait time.Duration
	// retryEvery: pause between refused writes. Tests set it small.
	retryEvery time.Duration
}

// Provisioner is safe for use by many goroutines.
type Provisioner struct {
	owners     OwnerAdder
	store      *tastore.Store
	dir        *directory.Directory
	linkWait   time.Duration
	retryEvery time.Duration
	// bySUPI serializes Create, Put and Delete of the same subscriber in this process.
	// Without it, two creates of one SUPI both add an owner and write the keys, and the
	// loser's owner stays in the TA for ever (owners cannot be deleted). Different
	// processes (two webconsoles) are not covered: see the keylock package.
	bySUPI keylock.Locks[string]
}

// New returns a Provisioner. dir must use the same store.
func New(owners OwnerAdder, store *tastore.Store, dir *directory.Directory, opts Options) *Provisioner {
	p := &Provisioner{owners: owners, store: store, dir: dir,
		linkWait: opts.LinkWait, retryEvery: opts.retryEvery}
	if p.linkWait <= 0 {
		p.linkWait = DefaultLinkWait
	}
	if p.retryEvery <= 0 {
		p.retryEvery = 100 * time.Millisecond
	}
	return p
}

// Subscriber is a subscriber that exists in the phonebook.
type Subscriber struct {
	SUPI  string
	Owner uint64
	p     *Provisioner
}

// Lookup finds a subscriber. The error wraps ErrNotFound if it is not in the phonebook.
func (p *Provisioner) Lookup(ctx context.Context, supi string) (Subscriber, error) {
	e, err := p.dir.Lookup(ctx, supi)
	if err != nil {
		return Subscriber{}, err
	}
	return Subscriber{SUPI: supi, Owner: e.OwnerID, p: p}, nil
}

// List returns all subscribers, sorted by SUPI.
func (p *Provisioner) List(ctx context.Context) ([]Subscriber, error) {
	entries, err := p.dir.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Subscriber, 0, len(entries))
	for supi, e := range entries {
		out = append(out, Subscriber{SUPI: supi, Owner: e.OwnerID, p: p})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SUPI < out[j].SUPI })
	return out, nil
}

// Create adds a new subscriber with its data. The error wraps ErrExists if the
// subscriber is in the phonebook already, and ErrBadData if d is invalid.
func (p *Provisioner) Create(ctx context.Context, supi string, d Data) (Subscriber, error) {
	unlock := p.bySUPI.Lock(supi)
	defer unlock()
	return p.create(ctx, supi, d)
}

// create is Create without the lock; the caller holds p.bySUPI for supi.
func (p *Provisioner) create(ctx context.Context, supi string, d Data) (Subscriber, error) {
	// Before AddOwner: a SUPI the phonebook refuses would leave a permanent, unused owner.
	if err := checkSUPI(supi); err != nil {
		return Subscriber{}, fmt.Errorf("provision create: %w", err)
	}
	plan, err := makePlan(d)
	if err != nil {
		return Subscriber{}, fmt.Errorf("provision create: %w", err)
	}
	// Check first, so that a duplicate does not cost a new (permanent) owner.
	switch _, err := p.dir.Lookup(ctx, supi); {
	case err == nil:
		return Subscriber{}, fmt.Errorf("provision create: %w", ErrExists)
	case !errors.Is(err, ErrNotFound):
		return Subscriber{}, fmt.Errorf("provision create: %w", err)
	}

	owner, err := p.owners.AddOwner(ctx)
	if err != nil {
		return Subscriber{}, fmt.Errorf("provision create: add owner: %w", err)
	}
	if err := p.apply(ctx, owner, plan, time.Now().Add(p.linkWait)); err != nil {
		return Subscriber{}, fmt.Errorf("provision create (owner %d, not registered): %w", owner, err)
	}
	// Last step: from now on the UDR can find the subscriber.
	if err := p.dir.Register(ctx, supi, directory.Entry{OwnerID: owner}); err != nil {
		return Subscriber{}, fmt.Errorf("provision create (owner %d): %w", owner, err)
	}
	return Subscriber{SUPI: supi, Owner: owner, p: p}, nil
}

// Put writes the subscriber's data, replacing the given records and item sets.
// Records not named in d stay as they are (e.g. data the UDR wrote at runtime).
// If the subscriber does not exist yet, Put creates it (created = true).
func (p *Provisioner) Put(ctx context.Context, supi string, d Data) (created bool, err error) {
	unlock := p.bySUPI.Lock(supi)
	defer unlock()
	plan, err := makePlan(d)
	if err != nil {
		return false, fmt.Errorf("provision put: %w", err)
	}
	s, err := p.Lookup(ctx, supi)
	if errors.Is(err, ErrNotFound) {
		if _, err := p.create(ctx, supi, d); err != nil {
			return false, err
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("provision put: %w", err)
	}
	if err := p.apply(ctx, s.Owner, plan, time.Time{}); err != nil {
		return false, fmt.Errorf("provision put (owner %d): %w", s.Owner, err)
	}
	return false, nil
}

// Delete clears all data of the subscriber, then removes its phonebook entry.
// existed is false if the subscriber was not in the phonebook.
// The owner itself stays in the TA: the TA cannot delete owners.
func (p *Provisioner) Delete(ctx context.Context, supi string) (existed bool, err error) {
	unlock := p.bySUPI.Lock(supi)
	defer unlock()
	s, err := p.Lookup(ctx, supi)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("provision delete: %w", err)
	}
	for _, cat := range schema.SubscriberCategories() {
		records, err := p.store.List(ctx, s.Owner, cat, "")
		if err != nil {
			return true, fmt.Errorf("provision delete (owner %d): %w", s.Owner, err)
		}
		for _, name := range sortedKeys(records) {
			k := tastore.Key{Owner: s.Owner, Category: cat, Name: name}
			if _, err := p.store.Delete(ctx, k); err != nil {
				return true, fmt.Errorf("provision delete (owner %d): %w", s.Owner, err)
			}
		}
	}
	// Last step: the subscriber disappears for the UDR (after its phonebook cache TTL).
	if err := p.dir.Remove(ctx, supi); err != nil {
		return true, fmt.Errorf("provision delete (owner %d): %w", s.Owner, err)
	}
	return true, nil
}

// Get reads one record of the subscriber. The error wraps ErrNotFound if it is missing.
func (s Subscriber) Get(ctx context.Context, coll string, params schema.Params) ([]byte, error) {
	r, err := subscriberResource(coll)
	if err != nil {
		return nil, err
	}
	key, err := r.Key(params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadData, err)
	}
	return s.p.store.Get(ctx, tastore.Key{Owner: s.Owner, Category: r.Category, Name: key})
}

// Items reads all items of a list, as item ID -> JSON. A record written before items
// existed (e.g. the old single "smData_<plmn>") is returned with item ID "".
func (s Subscriber) Items(ctx context.Context, coll string, params schema.Params) (map[string][]byte, error) {
	r, err := subscriberResource(coll)
	if err != nil {
		return nil, err
	}
	prefix, err := r.ListPrefix(params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadData, err)
	}
	records, err := s.p.store.List(ctx, s.Owner, r.Category, prefix)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(records))
	for name, data := range records {
		if schema.InList(name, prefix) {
			out[strings.TrimPrefix(strings.TrimPrefix(name, prefix), schema.ItemSep)] = data
		}
	}
	return out, nil
}

// Each reads the records of a collection for every value of its key parameter, as
// value -> JSON. Example: amData of all PLMNs, {"20893": ...}.
func (s Subscriber) Each(ctx context.Context, coll string) (map[string][]byte, error) {
	r, err := subscriberResource(coll)
	if err != nil {
		return nil, err
	}
	prefix, ok := r.ParamPrefix()
	if !ok {
		return nil, fmt.Errorf("%w: %s has no key parameter", ErrBadData, coll)
	}
	records, err := s.p.store.List(ctx, s.Owner, r.Category, prefix)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(records))
	for name, data := range records {
		if v, ok := r.ParamOf(name); ok {
			out[v] = data
		}
	}
	return out, nil
}

// --- internal -------------------------------------------------------------------------

// write is one record to write (the owner is filled in by apply).
type write struct {
	cat  byte
	name string
	typ  string
	data []byte
}

// set is one item set: write items, then delete the other items of the list.
type set struct {
	cat    byte
	prefix string
	typ    string
	items  []write
}

type plan struct {
	writes []write
	sets   []set
}

// makePlan checks all of d and builds the keys, BEFORE anything is written.
func makePlan(d Data) (plan, error) {
	var pl plan
	for _, rec := range d.Records {
		r, err := subscriberResource(rec.Coll)
		if err != nil {
			return plan{}, err
		}
		key, err := r.Key(rec.Params)
		if err != nil {
			return plan{}, fmt.Errorf("%w: %w", ErrBadData, err)
		}
		if !json.Valid(rec.Data) {
			return plan{}, fmt.Errorf("%w: %s: invalid JSON", ErrBadData, rec.Coll)
		}
		pl.writes = append(pl.writes, write{cat: r.Category, name: key, typ: r.Type, data: rec.Data})
	}
	for _, is := range d.Sets {
		r, err := subscriberResource(is.Coll)
		if err != nil {
			return plan{}, err
		}
		prefix, err := r.ListPrefix(is.Params)
		if err != nil {
			return plan{}, fmt.Errorf("%w: %w", ErrBadData, err)
		}
		s := set{cat: r.Category, prefix: prefix, typ: r.Type}
		for _, id := range sortedKeys(is.Items) {
			key, err := r.ItemKey(is.Params, id)
			if err != nil {
				return plan{}, fmt.Errorf("%w: %w", ErrBadData, err)
			}
			if !json.Valid(is.Items[id]) {
				return plan{}, fmt.Errorf("%w: %s item %q: invalid JSON", ErrBadData, is.Coll, id)
			}
			s.items = append(s.items, write{cat: r.Category, name: key, typ: r.Type, data: is.Items[id]})
		}
		pl.sets = append(pl.sets, s)
	}
	return pl, nil
}

// apply writes a plan into one owner. Writes refused with ErrDenied are retried until
// linkUntil (a zero time: no retry).
func (p *Provisioner) apply(ctx context.Context, owner uint64, pl plan, linkUntil time.Time) error {
	for _, w := range pl.writes {
		if err := p.put(ctx, owner, w, linkUntil); err != nil {
			return err
		}
	}
	for _, s := range pl.sets {
		keep := make(map[string]bool, len(s.items))
		for _, w := range s.items {
			if err := p.put(ctx, owner, w, linkUntil); err != nil {
				return err
			}
			keep[w.name] = true
		}
		existing, err := p.store.List(ctx, owner, s.cat, s.prefix)
		if err != nil {
			return err
		}
		for _, name := range sortedKeys(existing) {
			if keep[name] || !schema.InList(name, s.prefix) {
				continue
			}
			if _, err := p.store.Delete(ctx, tastore.Key{Owner: owner, Category: s.cat, Name: name}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Provisioner) put(ctx context.Context, owner uint64, w write, linkUntil time.Time) error {
	k := tastore.Key{Owner: owner, Category: w.cat, Name: w.name}
	for {
		_, err := p.store.Put(ctx, k, w.typ, w.data)
		if err == nil || !errors.Is(err, taconn.ErrDenied) || time.Now().After(linkUntil) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (while waiting for the admin link: %w)", ctx.Err(), err)
		case <-time.After(p.retryEvery):
		}
	}
}

// subscriberResource looks up a collection and checks that it is subscriber data.
// provision never writes core data (shared data, application data).
// maxSUPILen bounds the phonebook key; real SUPIs (imsi-, nai-, gci-, gli-) are far shorter.
const maxSUPILen = 256

// checkSUPI refuses SUPIs that cannot be a phonebook key: empty, with surrounding
// spaces, or too long. TS 29.505 allows almost any other string, so no stricter pattern.
func checkSUPI(supi string) error {
	if supi == "" || strings.TrimSpace(supi) != supi || len(supi) > maxSUPILen {
		return fmt.Errorf("%w: invalid SUPI", ErrBadData)
	}
	return nil
}

func subscriberResource(coll string) (schema.Resource, error) {
	r, err := schema.Lookup(coll)
	if err != nil {
		return schema.Resource{}, fmt.Errorf("%w: %w", ErrBadData, err)
	}
	if r.Owner != schema.OwnerSubscriber {
		return schema.Resource{}, fmt.Errorf("%w: %s is not subscriber data", ErrBadData, coll)
	}
	return r, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
