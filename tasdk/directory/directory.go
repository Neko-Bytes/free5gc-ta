// Package directory is the phonebook: it maps a subscriber (SUPI / ueId) to the TA
// owner that holds the subscriber's data.
//
// The phonebook lives in the TA itself (core owner, category schema.CatPhonebook,
// key "ue-map/<SUPI>"), so UDR and the webconsole see the same entries. Each process
// keeps a small cache in RAM to avoid one extra TA read per Nudr request.
//
// It also holds the GPSI index (key "gpsi-map/<GPSI>" -> SUPI, gpsi.go), so that a
// subscriber can be found by its MSISDN without MongoDB (decisions D34).
//
// Who calls what:
//   - UDR:        Lookup, and LookupGPSI for identity data. UDR never creates subscribers.
//   - webconsole: Register, Remove and the GPSI writes (through package provision).
package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

// DefaultCacheTTL is how long a cached entry is trusted when Options.CacheTTL is 0.
//
// Why a limit at all: the webconsole runs in another process. If it deletes a
// subscriber and creates it again, the subscriber gets a NEW owner, and this cache
// would still point to the old one. The TTL bounds that time until the TA can push
// changes to us (plan phase 9, subscribe_value_updates).
const DefaultCacheTTL = 30 * time.Second

const entryType = "phonebookEntry"

var (
	// ErrNotFound: the subscriber has no phonebook entry. Same value as
	// tastore.ErrNotFound, so either errors.Is check works.
	ErrNotFound = tastore.ErrNotFound
	// ErrExists: Register found an entry for this subscriber already.
	ErrExists = errors.New("directory: subscriber already registered")
	// ErrBadEntry: the stored entry cannot be understood.
	ErrBadEntry = errors.New("directory: bad phonebook entry")
	// ErrGPSITaken: RegisterGPSI found the GPSI mapped to another subscriber.
	ErrGPSITaken = errors.New("directory: GPSI belongs to another subscriber")
)

// Entry is one phonebook value.
type Entry struct {
	OwnerID uint64 `json:"ownerId"`
	// HomeDID is the subscriber's DID (plan phase 9). Empty until then.
	HomeDID string `json:"homeDid,omitempty"`
}

// Options tune a Directory. The zero value is fine.
type Options struct {
	// CacheTTL: how long a cached entry is used. 0 means DefaultCacheTTL;
	// a negative value turns the cache off.
	CacheTTL time.Duration
	// now returns the current time; tests replace it to move time forward.
	now func() time.Time
}

// Directory is safe for use by many goroutines.
type Directory struct {
	store *tastore.Store
	owner uint64 // the owner that holds the phonebook (the core)
	ttl   time.Duration
	now   func() time.Time

	mu    sync.Mutex // guards cache and gen
	cache map[string]cached
	// gen counts Forget calls. A Lookup caches its TA answer only if gen did not change
	// while it read: an entry removed during the read must not come back into the cache.
	gen uint64
}

type cached struct {
	entry   Entry
	expires time.Time
}

// New returns a Directory whose phonebook belongs to phonebookOwner (the core's owner,
// e.g. conn.OwnerID()).
func New(store *tastore.Store, phonebookOwner uint64, opts Options) *Directory {
	ttl := opts.CacheTTL
	if ttl == 0 {
		ttl = DefaultCacheTTL
	}
	now := opts.now
	if now == nil {
		now = time.Now
	}
	return &Directory{store: store, owner: phonebookOwner, ttl: ttl, now: now, cache: make(map[string]cached)}
}

func (d *Directory) key(supi string) tastore.Key {
	return tastore.Key{Owner: d.owner, Category: schema.CatPhonebook, Name: schema.PhonebookKey(supi)}
}

// Lookup returns the subscriber's entry, or an error that wraps ErrNotFound.
func (d *Directory) Lookup(ctx context.Context, supi string) (Entry, error) {
	if strings.TrimSpace(supi) == "" {
		return Entry{}, fmt.Errorf("directory lookup: empty SUPI: %w", ErrNotFound)
	}
	e, gen, ok := d.fromCache(supi)
	if ok {
		return e, nil
	}

	// The lock is NOT held during the TA call: lookups of different subscribers
	// must not wait for each other.
	data, err := d.store.Get(ctx, d.key(supi))
	if err != nil {
		return Entry{}, fmt.Errorf("directory lookup: %w", redact(err, supi))
	}
	e, err = decodeEntry(data)
	if err != nil {
		return Entry{}, fmt.Errorf("directory lookup: %w", err)
	}
	d.toCacheIf(supi, e, gen)
	return e, nil
}

// Register adds a subscriber. It fails with ErrExists if an entry is already there,
// and then writes nothing. (The check is atomic only within this process.)
func (d *Directory) Register(ctx context.Context, supi string, e Entry) error {
	if strings.TrimSpace(supi) == "" {
		return fmt.Errorf("directory register: %w: empty SUPI", ErrBadEntry)
	}
	if e.OwnerID == 0 {
		return fmt.Errorf("directory register: %w: owner 0", ErrBadEntry)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("directory register: %w", err)
	}
	_, _, err = d.store.Update(ctx, d.key(supi), entryType, func(current []byte) ([]byte, error) {
		if current != nil {
			return nil, ErrExists
		}
		return data, nil
	})
	if err != nil {
		return fmt.Errorf("directory register: %w", redact(err, supi))
	}
	d.toCache(supi, e)
	return nil
}

// Remove deletes the subscriber's entry. Removing a missing entry is not an error.
func (d *Directory) Remove(ctx context.Context, supi string) error {
	_, err := d.store.Delete(ctx, d.key(supi))
	// Forget AFTER the delete: a Lookup between the two steps would otherwise cache the
	// entry again. Also on error: the state in the TA is then unknown, so ask it next time.
	d.Forget(supi)
	if err != nil {
		return fmt.Errorf("directory remove: %w", redact(err, supi))
	}
	return nil
}

// Forget drops the cached entry of one subscriber, so the next Lookup asks the TA.
// Lookups that are reading from the TA at this moment do not cache their answer.
func (d *Directory) Forget(supi string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.cache, supi)
	d.gen++
}

// List returns all subscribers in the phonebook (SUPI -> entry). It does not use the
// cache. The webconsole uses it for its subscriber list.
func (d *Directory) List(ctx context.Context) (map[string]Entry, error) {
	records, err := d.store.List(ctx, d.owner, schema.CatPhonebook, schema.PhonebookPrefix)
	if err != nil {
		return nil, fmt.Errorf("directory list: %w", err)
	}
	out := make(map[string]Entry, len(records))
	for name, data := range records {
		e, err := decodeEntry(data)
		if err != nil {
			return nil, fmt.Errorf("directory list: %w", redact(err, name))
		}
		out[strings.TrimPrefix(name, schema.PhonebookPrefix)] = e
	}
	return out, nil
}

// fromCache returns the cached entry, or ok=false and the current gen for toCacheIf.
func (d *Directory) fromCache(supi string) (e Entry, gen uint64, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ttl < 0 {
		return Entry{}, d.gen, false
	}
	c, found := d.cache[supi]
	if !found || !d.now().Before(c.expires) {
		return Entry{}, d.gen, false
	}
	return c.entry, d.gen, true
}

func (d *Directory) toCache(supi string, e Entry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.put(supi, e)
}

// toCacheIf caches e only if no Forget ran since fromCache returned gen.
func (d *Directory) toCacheIf(supi string, e Entry, gen uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gen == gen {
		d.put(supi, e)
	}
}

// put needs d.mu.
func (d *Directory) put(supi string, e Entry) {
	if d.ttl < 0 {
		return
	}
	d.cache[supi] = cached{entry: e, expires: d.now().Add(d.ttl)}
}

// redact hides a subscriber identifier in an error text (it can come back in the key
// that tastore and taconn print), so that it does not reach logs or answers. The
// error chain stays intact for errors.Is and errors.As.
func redact(err error, id string) error { return redactAs(err, id, "<supi>") }

// redactAs is redact with another placeholder (e.g. "<gpsi>").
func redactAs(err error, id, placeholder string) error {
	if err == nil || id == "" {
		return err
	}
	return redactedError{err: err, id: id, placeholder: placeholder}
}

type redactedError struct {
	err         error
	id          string
	placeholder string
}

func (r redactedError) Error() string { return strings.ReplaceAll(r.err.Error(), r.id, r.placeholder) }
func (r redactedError) Unwrap() error { return r.err }

// decodeEntry reads the current form {"ownerId":5,...} and the legacy form 5
// (a bare number, written by the code before tasdk: NFs/udr/internal/ta/phonebook.go).
func decodeEntry(data []byte) (Entry, error) {
	var e Entry
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal(data, &e); err != nil {
			return Entry{}, fmt.Errorf("%w: %w", ErrBadEntry, err)
		}
	} else if err := json.Unmarshal(data, &e.OwnerID); err != nil {
		return Entry{}, fmt.Errorf("%w: neither an object nor a number: %w", ErrBadEntry, err)
	}
	if e.OwnerID == 0 {
		return Entry{}, fmt.Errorf("%w: owner 0", ErrBadEntry)
	}
	return e, nil
}
