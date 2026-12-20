package tastore

import (
	"bytes"
	"context"
	"sync"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// MemBackend is an in-memory Backend for tests. It behaves like the TA in the ways
// tastore relies on: a missing key reads as empty bytes, and nothing is ever removed.
//
// Other packages (directory, the UDR adapter) use it in their tests too:
//
//	store := tastore.New(tastore.NewMemBackend())
type MemBackend struct {
	mu     sync.Mutex
	data   map[taconn.Location][]byte
	err    error // if set, every call fails with it
	writes int   // number of Write calls (tests check "nothing was written")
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
	if m.err != nil {
		return nil, m.err
	}
	return bytes.Clone(m.data[l]), nil
}

// Write implements Backend.
func (m *MemBackend) Write(_ context.Context, l taconn.Location, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.data[l] = bytes.Clone(value)
	m.writes++
	return nil
}

// ListCategory implements Backend.
func (m *MemBackend) ListCategory(_ context.Context, owner uint64, category byte) (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	out := make(map[string][]byte)
	for l, v := range m.data {
		if l.Owner == owner && l.Category == category {
			out[l.Key] = bytes.Clone(v)
		}
	}
	return out, nil
}
