// Package directory is the phonebook: it maps a subscriber (SUPI / ueId) to the TA
// owner that holds the subscriber's data.
//
// The phonebook lives in the TA itself (core owner, category schema.CatPhonebook,
// key "ue-map/<SUPI>"), so UDR and the webconsole see the same entries. Each process
// keeps a small cache in RAM to avoid one extra TA read per Nudr request.
//
// Who calls what:
//   - UDR:        Lookup only. UDR never creates subscribers.
//   - webconsole: Register and Remove (through package provision, plan phase 6).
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
// changes to us (plan phase 8, subscribe_value_updates).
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
)

// Entry is one phonebook value.
type Entry struct {
	OwnerID uint64 `json:"ownerId"`
	// HomeDID is the subscriber's DID (plan phase 8). Empty until then.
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

	mu    sync.Mutex // guards cache
	cache map[string]cached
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
	if e, ok := d.fromCache(supi); ok {
		return e, nil
	}

	// The lock is NOT held during the TA call: lookups of different subscribers
	// must not wait for each other.
	data, err := d.store.Get(ctx, d.key(supi))
	if err != nil {
		return Entry{}, fmt.Errorf("directory lookup %s: %w", supi, err)
	}
	e, err := decodeEntry(data)
	if err != nil {
		return Entry{}, fmt.Errorf("directory lookup %s: %w", supi, err)
	}
	d.toCache(supi, e)
	return e, nil
}

// Register adds a subscriber. It fails with ErrExists if an entry is already there,
// and then writes nothing. (The check is atomic only within this process.)
func (d *Directory) Register(ctx context.Context, supi string, e Entry) error {
	if strings.TrimSpace(supi) == "" {
		return fmt.Errorf("directory register: %w: empty SUPI", ErrBadEntry)
	}
	if e.OwnerID == 0 {
		return fmt.Errorf("directory register %s: %w: owner 0", supi, ErrBadEntry)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("directory register %s: %w", supi, err)
	}
	_, _, err = d.store.Update(ctx, d.key(supi), entryType, func(current []byte) ([]byte, error) {
		if current != nil {
			return nil, ErrExists
		}
		return data, nil
	})
	if err != nil {
		return fmt.Errorf("directory register %s: %w", supi, err)
	}
	d.toCache(supi, e)
	return nil
}

// Remove deletes the subscriber's entry. Removing a missing entry is not an error.
func (d *Directory) Remove(ctx context.Context, supi string) error {
	d.Forget(supi)
	if _, err := d.store.Delete(ctx, d.key(supi)); err != nil {
		return fmt.Errorf("directory remove %s: %w", supi, err)
	}
	return nil
}

// Forget drops the cached entry of one subscriber, so the next Lookup asks the TA.
func (d *Directory) Forget(supi string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.cache, supi)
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
			return nil, fmt.Errorf("directory list %s: %w", name, err)
		}
		out[strings.TrimPrefix(name, schema.PhonebookPrefix)] = e
	}
	return out, nil
}

func (d *Directory) fromCache(supi string) (Entry, bool) {
	if d.ttl < 0 {
		return Entry{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.cache[supi]
	if !ok || !d.now().Before(c.expires) {
		return Entry{}, false
	}
	return c.entry, true
}

func (d *Directory) toCache(supi string, e Entry) {
	if d.ttl < 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cache[supi] = cached{entry: e, expires: d.now().Add(d.ttl)}
}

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
