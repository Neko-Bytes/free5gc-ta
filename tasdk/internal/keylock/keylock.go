// Package keylock gives every key its own mutex, so that work on DIFFERENT keys does
// not wait, while work on the SAME key takes turns. tastore locks a record key during
// read-modify-write; provision locks a SUPI during create, put and delete.
//
// Entries are removed when nobody holds or waits for them (refs == 0), so the map does
// not grow with every key ever seen.
//
// Limit: this protects only within one process. Two UDR instances, or UDR and the
// webconsole, can still overwrite each other; the TA has no conditional write.
package keylock

import "sync"

// Locks is ready to use as its zero value. It must not be copied after first use.
type Locks[K comparable] struct {
	mu sync.Mutex // guards m and every refs field
	m  map[K]*entry
}

type entry struct {
	mu   sync.Mutex
	refs int
}

// Lock blocks until the caller owns k and returns the function that releases it.
// Use it as:
//
//	unlock := l.Lock(k)
//	defer unlock()
func (l *Locks[K]) Lock(k K) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[K]*entry)
	}
	e := l.m[k]
	if e == nil {
		e = &entry{}
		l.m[k] = e
	}
	e.refs++
	l.mu.Unlock()

	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		l.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(l.m, k)
		}
		l.mu.Unlock()
	}
}

// Size returns the number of live entries. Only tests call it.
func (l *Locks[K]) Size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}
