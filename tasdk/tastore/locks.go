package tastore

import "sync"

// keyLocks gives every Key its own mutex, so that writes to DIFFERENT keys do not wait
// for each other, while writes to the SAME key take turns.
//
// Entries are removed when nobody holds or waits for them (refs == 0), so the map does
// not grow with every subscriber ever seen.
//
// Limit: this protects only within one process. Two UDR instances, or UDR and the
// webconsole, can still overwrite each other; the TA has no conditional write.
type keyLocks struct {
	mu sync.Mutex // guards m and every refs field
	m  map[Key]*keyLock
}

type keyLock struct {
	mu   sync.Mutex
	refs int
}

// lock blocks until the caller owns k and returns the function that releases it.
// Use it as:
//
//	unlock := l.lock(k)
//	defer unlock()
func (l *keyLocks) lock(k Key) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[Key]*keyLock)
	}
	e := l.m[k]
	if e == nil {
		e = &keyLock{}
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

// size returns the number of live entries. Only the tests call it.
func (l *keyLocks) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}
