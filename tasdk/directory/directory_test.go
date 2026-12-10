package directory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

const (
	core = uint64(1)
	supi = "imsi-208930000000001"
)

// fakeClock lets a test move time forward without sleeping.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newTestDirectory(opts Options) (*Directory, *tastore.MemBackend, *fakeClock) {
	b := tastore.NewMemBackend()
	clock := &fakeClock{t: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	opts.now = clock.now
	return New(tastore.New(b), core, opts), b, clock
}

func phonebookLoc(s string) taconn.Location {
	return taconn.Location{Owner: core, Category: schema.CatPhonebook, Key: schema.PhonebookKey(s)}
}

func TestRegisterThenLookup(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	ctx := context.Background()

	if err := d.Register(ctx, supi, Entry{OwnerID: 42}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	e, err := d.Lookup(ctx, supi)
	if err != nil || e.OwnerID != 42 {
		t.Fatalf("Lookup = (%+v, %v), want owner 42", e, err)
	}
}

func TestLookupMissing(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	if _, err := d.Lookup(context.Background(), supi); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup error = %v, want ErrNotFound", err)
	}
	if _, err := d.Lookup(context.Background(), " "); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup(empty) error = %v, want ErrNotFound", err)
	}
}

func TestReadsLegacyNumberEntry(t *testing.T) {
	d, b, _ := newTestDirectory(Options{})
	b.SetRaw(phonebookLoc(supi), []byte("7")) // written by the code before tasdk
	e, err := d.Lookup(context.Background(), supi)
	if err != nil || e.OwnerID != 7 {
		t.Fatalf("Lookup legacy = (%+v, %v), want owner 7", e, err)
	}
}

func TestBadEntries(t *testing.T) {
	for _, raw := range []string{"0", `"abc"`, `{"ownerId":0}`, `[1]`} {
		d, b, _ := newTestDirectory(Options{})
		b.SetRaw(phonebookLoc(supi), []byte(raw))
		if _, err := d.Lookup(context.Background(), supi); !errors.Is(err, ErrBadEntry) {
			t.Errorf("Lookup(%s) error = %v, want ErrBadEntry", raw, err)
		}
	}
}

func TestRegisterTwiceFailsAndKeepsFirst(t *testing.T) {
	d, b, _ := newTestDirectory(Options{CacheTTL: -1})
	ctx := context.Background()
	if err := d.Register(ctx, supi, Entry{OwnerID: 42}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	writes := b.Writes()
	if err := d.Register(ctx, supi, Entry{OwnerID: 43}); !errors.Is(err, ErrExists) {
		t.Fatalf("second Register error = %v, want ErrExists", err)
	}
	if b.Writes() != writes {
		t.Errorf("second Register wrote to the TA")
	}
	if e, _ := d.Lookup(ctx, supi); e.OwnerID != 42 {
		t.Errorf("owner = %d after failed Register, want 42", e.OwnerID)
	}
}

func TestRegisterRejectsBadInput(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	if err := d.Register(context.Background(), supi, Entry{}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("Register(owner 0) error = %v, want ErrBadEntry", err)
	}
	if err := d.Register(context.Background(), "", Entry{OwnerID: 1}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("Register(empty SUPI) error = %v, want ErrBadEntry", err)
	}
}

func TestRemove(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	ctx := context.Background()
	if err := d.Register(ctx, supi, Entry{OwnerID: 42}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := d.Remove(ctx, supi); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := d.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup after Remove error = %v, want ErrNotFound", err)
	}
	if err := d.Remove(ctx, supi); err != nil {
		t.Fatalf("second Remove: %v, want nil", err)
	}
	// After a Remove, the subscriber can be registered again (new owner).
	if err := d.Register(ctx, supi, Entry{OwnerID: 99}); err != nil {
		t.Fatalf("Register after Remove: %v", err)
	}
}

func TestCacheAvoidsTAReadUntilTTL(t *testing.T) {
	d, b, clock := newTestDirectory(Options{CacheTTL: 10 * time.Second})
	ctx := context.Background()
	if err := d.Register(ctx, supi, Entry{OwnerID: 42}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// TA goes down: a cached entry still works.
	b.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))
	if e, err := d.Lookup(ctx, supi); err != nil || e.OwnerID != 42 {
		t.Fatalf("cached Lookup = (%+v, %v), want owner 42", e, err)
	}

	// After the TTL the TA is asked again, and its error comes through (not "not found").
	clock.advance(11 * time.Second)
	_, err := d.Lookup(ctx, supi)
	if !errors.Is(err, taconn.ErrUnavailable) {
		t.Fatalf("Lookup after TTL error = %v, want taconn.ErrUnavailable", err)
	}
}

func TestForget(t *testing.T) {
	d, b, _ := newTestDirectory(Options{})
	ctx := context.Background()
	if err := d.Register(ctx, supi, Entry{OwnerID: 42}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	// Another process (webconsole) re-provisions the subscriber with a new owner.
	b.SetRaw(phonebookLoc(supi), []byte(`{"tasdk":1,"t":"phonebookEntry","d":{"ownerId":77}}`))
	d.Forget(supi)
	if e, _ := d.Lookup(ctx, supi); e.OwnerID != 77 {
		t.Fatalf("owner after Forget = %d, want 77", e.OwnerID)
	}
}

func TestList(t *testing.T) {
	d, b, _ := newTestDirectory(Options{})
	ctx := context.Background()
	if err := d.Register(ctx, "imsi-1", Entry{OwnerID: 10}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	b.SetRaw(phonebookLoc("imsi-2"), []byte("11")) // legacy
	if err := d.Register(ctx, "imsi-3", Entry{OwnerID: 12}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := d.Remove(ctx, "imsi-3"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	got, err := d.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 || got["imsi-1"].OwnerID != 10 || got["imsi-2"].OwnerID != 11 {
		t.Errorf("List = %+v, want imsi-1 -> 10 and imsi-2 -> 11", got)
	}
}

func TestParallelLookups(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	ctx := context.Background()
	for i := range 10 {
		if err := d.Register(ctx, fmt.Sprintf("imsi-%d", i), Entry{OwnerID: uint64(100 + i)}); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			s := fmt.Sprintf("imsi-%d", i%10)
			if i%7 == 0 {
				d.Forget(s)
			}
			if e, err := d.Lookup(ctx, s); err != nil || e.OwnerID != uint64(100+i%10) {
				t.Errorf("Lookup(%s) = (%+v, %v)", s, e, err)
			}
		})
	}
	wg.Wait()
}

// pausingBackend holds the first phonebook read until the test releases it, so a test
// can run Remove while a Lookup is half-way through its TA read.
type pausingBackend struct {
	*tastore.MemBackend
	paused  atomic.Bool   // not sync.Once: Remove's own read must not wait for this one
	reached chan struct{} // closed when the read has its answer
	release chan struct{} // the read returns after this is closed
}

func (p *pausingBackend) Read(ctx context.Context, l taconn.Location) ([]byte, error) {
	v, err := p.MemBackend.Read(ctx, l)
	if l == phonebookLoc(supi) && p.paused.CompareAndSwap(false, true) {
		close(p.reached)
		<-p.release
	}
	return v, err
}

func TestRemoveDuringLookupDoesNotCacheTheOldEntry(t *testing.T) {
	ctx := context.Background()
	b := &pausingBackend{MemBackend: tastore.NewMemBackend(),
		reached: make(chan struct{}), release: make(chan struct{})}
	b.SetRaw(phonebookLoc(supi), []byte(`{"ownerId":7}`))
	d := New(tastore.New(b), core, Options{CacheTTL: time.Hour})

	done := make(chan error, 1)
	go func() {
		_, err := d.Lookup(ctx, supi) // reads the entry, then waits in pausingBackend
		done <- err
	}()
	<-b.reached
	if err := d.Remove(ctx, supi); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	close(b.release)
	if err := <-done; err != nil {
		t.Fatalf("Lookup: %v", err) // it read the entry before the delete: fine
	}

	if e, err := d.Lookup(ctx, supi); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup after Remove = (%+v, %v), want ErrNotFound (stale cache)", e, err)
	}
}

func TestErrorsDoNotContainTheSUPI(t *testing.T) {
	d, b, _ := newTestDirectory(Options{CacheTTL: -1})
	ctx := context.Background()
	b.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))
	for name, err := range map[string]error{
		"lookup":   func() error { _, err := d.Lookup(ctx, supi); return err }(),
		"register": d.Register(ctx, supi, Entry{OwnerID: 5}),
		"remove":   d.Remove(ctx, supi),
	} {
		t.Run(name, func(t *testing.T) {
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), supi) {
				t.Errorf("error text contains the SUPI: %v", err)
			}
			if !errors.Is(err, taconn.ErrUnavailable) {
				t.Errorf("error chain lost the kind: %v", err)
			}
		})
	}
}
