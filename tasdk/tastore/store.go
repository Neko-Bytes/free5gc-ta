package tastore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/internal/keylock"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// Backend is what Store needs from below: raw bytes in, raw bytes out.
// *taconn.Conn and *MemBackend both have exactly these methods, so both satisfy it
// automatically (Go has no "implements" keyword).
type Backend interface {
	Read(ctx context.Context, l taconn.Location) ([]byte, error)
	Write(ctx context.Context, l taconn.Location, value []byte) error
	ListCategory(ctx context.Context, owner uint64, category byte) (map[string][]byte, error)
}

// Compile-time checks: the build fails here if one of them stops matching Backend.
var (
	_ Backend = (*taconn.Conn)(nil)
	_ Backend = (*MemBackend)(nil)
)

// Key addresses one record.
type Key struct {
	Owner    uint64
	Category byte
	Name     string
}

// taCategoryKey is the key [0] that the TA writes (value [0]) into each category it creates
// for a new owner: category 0, and the admin data categories 1-4 (trust-anchor
// src/api/rpc.rs, add_owner). It belongs to the TA: List never returns it, so no
// caller decodes, changes or deletes it.
const taCategoryKey = "\x00"

func (k Key) location() taconn.Location {
	return taconn.Location{Owner: k.Owner, Category: k.Category, Key: k.Name}
}

func (k Key) String() string { return k.location().String() }

// Store reads and writes JSON records. It is safe for use by many goroutines.
type Store struct {
	b     Backend
	locks keylock.Locks[Key]
}

// New returns a Store on top of b.
func New(b Backend) *Store {
	return &Store{b: b}
}

// Get returns the record's JSON data, or an error that wraps ErrNotFound.
// Errors from the backend (e.g. taconn.ErrUnavailable) are returned wrapped, so a
// caller can tell "no data" from "TA down".
func (s *Store) Get(ctx context.Context, k Key) ([]byte, error) {
	raw, err := s.b.Read(ctx, k.location())
	if err != nil {
		return nil, fmt.Errorf("tastore get %s: %w", k, err)
	}
	data, err := decode(raw)
	if err != nil {
		return nil, fmt.Errorf("tastore get %s: %w", k, err)
	}
	return data, nil
}

// Put stores data (JSON) as a record of type typ. created is true if no record
// existed before (Nudr: 201 Created instead of 200/204). If the record already holds
// this data, nothing is written (every TA write is a permanent audit-log entry).
func (s *Store) Put(ctx context.Context, k Key, typ string, data []byte) (created bool, err error) {
	value, err := encodeRecord(typ, data)
	if err != nil {
		return false, fmt.Errorf("tastore put %s: %w", k, err)
	}

	unlock := s.locks.Lock(k)
	defer unlock()

	raw, err := s.b.Read(ctx, k.location())
	if err != nil {
		return false, fmt.Errorf("tastore put %s: %w", k, err)
	}
	_, err = decode(raw)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, fmt.Errorf("tastore put %s: %w", k, err)
	}
	existed := err == nil
	if existed && sameRecord(raw, typ, data) {
		return false, nil
	}
	if err := s.b.Write(ctx, k.location(), value); err != nil {
		return false, fmt.Errorf("tastore put %s: %w", k, err)
	}
	return !existed, nil
}

// Delete writes an empty value. existed is false if there was nothing to delete; then
// nothing is written (every TA write is a permanent audit-log entry).
func (s *Store) Delete(ctx context.Context, k Key) (existed bool, err error) {
	unlock := s.locks.Lock(k)
	defer unlock()

	existed, err = s.exists(ctx, k)
	if err != nil || !existed {
		if err != nil {
			err = fmt.Errorf("tastore delete %s: %w", k, err)
		}
		return false, err
	}
	// An empty value, as the TA documents a delete (decisions D42): the TA has no delete
	// call, and an empty value reads like a key that was never written.
	if err := s.b.Write(ctx, k.location(), []byte{}); err != nil {
		return true, fmt.Errorf("tastore delete %s: %w", k, err)
	}
	return true, nil
}

// List returns the records of one category whose key starts with prefix ("" = all),
// as key -> JSON data. Deleted records are left out. Without a read link the error
// wraps taconn.ErrDenied, as for Get.
func (s *Store) List(ctx context.Context, owner uint64, category byte, prefix string) (map[string][]byte, error) {
	entries, err := s.listRaw(ctx, owner, category)
	if err != nil {
		return nil, fmt.Errorf("tastore list owner=%d cat=%#02x: %w", owner, category, err)
	}
	out := make(map[string][]byte)
	for name, raw := range entries {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		data, err := decode(raw)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("tastore list owner=%d cat=%#02x key=%q: %w", owner, category, name, err)
		}
		out[name] = data
	}
	return out, nil
}

// Clear deletes every value of one category, also values that are no tasdk envelope
// (e.g. written by a UE that took over its owner): it writes an empty value to each key
// that has a value, without decoding it. It leaves the keys in keep as they are. It returns
// how many keys it emptied.
func (s *Store) Clear(ctx context.Context, owner uint64, category byte, keep ...string) (int, error) {
	entries, err := s.listRaw(ctx, owner, category)
	if err != nil {
		return 0, fmt.Errorf("tastore clear owner=%d cat=%#02x: %w", owner, category, err)
	}
	n := 0
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		if len(entries[name]) == 0 || slices.Contains(keep, name) {
			continue // already deleted: every write is a permanent audit-log entry
		}
		k := Key{Owner: owner, Category: category, Name: name}
		unlock := s.locks.Lock(k)
		err := s.b.Write(ctx, k.location(), []byte{})
		unlock()
		if err != nil {
			return n, fmt.Errorf("tastore clear %s: %w", k, err)
		}
		n++
	}
	return n, nil
}

// listRaw returns the raw values of one category without taCategoryKey (D43). Without a
// read link it fails with ErrDenied: the TA answers get_category then with an empty
// list, not an error, but refuses a read. With a link the list is never empty in a
// category the TA created (it holds taCategoryKey), so the probe runs only when empty.
func (s *Store) listRaw(ctx context.Context, owner uint64, category byte) (map[string][]byte, error) {
	entries, err := s.b.ListCategory(ctx, owner, category)
	if err == nil && len(entries) == 0 {
		_, err = s.b.Read(ctx, taconn.Location{Owner: owner, Category: category, Key: taCategoryKey})
	}
	if err != nil {
		return nil, err
	}
	delete(entries, taCategoryKey)
	return entries, nil
}

// UpdateFunc gets the current JSON data (nil if the record does not exist) and returns
// the new JSON data. Returning an error cancels the update; nothing is written.
// Returning nil data leaves the record as it is (nothing is written, no error).
type UpdateFunc func(current []byte) (updated []byte, err error)

// Update is a read-modify-write that holds the key's lock the whole time, so two
// updates of the same key in this process cannot lose each other's change
// (e.g. two parallel SQN patches). It returns the data before and after.
// Nothing is written if the new data equals the stored record.
func (s *Store) Update(ctx context.Context, k Key, typ string, fn UpdateFunc) (before, after []byte, err error) {
	unlock := s.locks.Lock(k)
	defer unlock()

	raw, err := s.b.Read(ctx, k.location())
	if err != nil {
		return nil, nil, fmt.Errorf("tastore update %s: %w", k, err)
	}
	before, err = decode(raw)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, nil, fmt.Errorf("tastore update %s: %w", k, err)
	}

	after, err = fn(before)
	if err != nil {
		return nil, nil, fmt.Errorf("tastore update %s: %w", k, err)
	}
	if after == nil {
		return before, before, nil
	}
	if before != nil && sameRecord(raw, typ, after) {
		return before, after, nil
	}
	value, err := encodeRecord(typ, after)
	if err != nil {
		return nil, nil, fmt.Errorf("tastore update %s: %w", k, err)
	}
	if err := s.b.Write(ctx, k.location(), value); err != nil {
		return nil, nil, fmt.Errorf("tastore update %s: %w", k, err)
	}
	return before, after, nil
}

// exists reads k and reports whether it holds a live record.
func (s *Store) exists(ctx context.Context, k Key) (bool, error) {
	raw, err := s.b.Read(ctx, k.location())
	if err != nil {
		return false, err
	}
	_, err = decode(raw)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}
