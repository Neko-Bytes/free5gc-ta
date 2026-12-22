package tastore

import (
	"bytes"
	"context"
	"fmt"
	"sync"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// MemBackend is an in-memory Backend for tests. It behaves like the TA in the ways
// tastore relies on: a missing key reads as empty bytes, nothing is ever removed, and
// without a link (Unlink) reads and writes fail with ErrDenied while a list is empty.
//
// Other packages (directory, the UDR adapter) use it in their tests too:
//
//	store := tastore.New(tastore.NewMemBackend())
type MemBackend struct {
	mu     sync.Mutex
	data   map[taconn.Location][]byte
	err    error // if set, every call fails with it
	writes int   // number of Write calls (tests check "nothing was written")
	denied map[ownerCategory]bool
}

type ownerCategory struct {
	owner    uint64
	category byte
}

// NewMemBackend returns an empty MemBackend.
func NewMemBackend() *MemBackend {
	return &MemBackend{data: make(map[taconn.Location][]byte)}
}

// SetErr makes every following call fail with err (e.g. taconn.ErrUnavailable).
// SetErr(nil) restores normal behaviour.
func (m *MemBackend) SetErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

// SetRaw stores bytes as they are, without envelope (to simulate foreign or broken data).
func (m *MemBackend) SetRaw(l taconn.Location, value []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[l] = bytes.Clone(value)
}

// Unlink takes away the caller's link to one category of an owner, as when the owner
// lowers its trust in the core.
func (m *MemBackend) Unlink(owner uint64, category byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.denied == nil {
		m.denied = make(map[ownerCategory]bool)
	}
	m.denied[ownerCategory{owner, category}] = true
}

// fail returns the error a call on l gets, or nil. The caller holds m.mu.
func (m *MemBackend) fail(l taconn.Location) error {
	if m.err != nil {
		return m.err
	}
	if m.denied[ownerCategory{l.Owner, l.Category}] {
		return fmt.Errorf("mem: %w", taconn.ErrDenied)
	}
	return nil
}

// Writes returns how many Write calls succeeded.
func (m *MemBackend) Writes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writes
}

// Read implements Backend. bytes.Clone: the caller must not share memory with the map.
func (m *MemBackend) Read(_ context.Context, l taconn.Location) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(l); err != nil {
		return nil, err
	}
	return bytes.Clone(m.data[l]), nil
}

// Write implements Backend.
func (m *MemBackend) Write(_ context.Context, l taconn.Location, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(l); err != nil {
		return err
	}
	m.data[l] = bytes.Clone(value)
	m.writes++
	return nil
}

// ListCategory implements Backend. Without a link the list is empty, not an error, as
// at the TA (`get_category`).
func (m *MemBackend) ListCategory(_ context.Context, owner uint64, category byte) (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	out := make(map[string][]byte)
	if m.denied[ownerCategory{owner, category}] {
		return out, nil
	}
	for l, v := range m.data {
		if l.Owner == owner && l.Category == category {
			out[l.Key] = bytes.Clone(v)
		}
	}
	return out, nil
}
