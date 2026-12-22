package tastore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

var authKey = Key{Owner: 7, Category: 0x03, Name: "auth"}

func newTestStore() (*Store, *MemBackend) {
	b := NewMemBackend()
	return New(b), b
}

func TestPutReportsCreatedThenReplaced(t *testing.T) {
	s, _ := newTestStore()
	ctx := context.Background()

	created, err := s.Put(ctx, authKey, "authSubs", []byte(`{"n":1}`))
	if err != nil || !created {
		t.Fatalf("first Put = (%v, %v), want (true, nil)", created, err)
	}
	created, err = s.Put(ctx, authKey, "authSubs", []byte(`{"n":2}`))
	if err != nil || created {
		t.Fatalf("second Put = (%v, %v), want (false, nil)", created, err)
	}
	got, err := s.Get(ctx, authKey)
	if err != nil || string(got) != `{"n":2}` {
		t.Fatalf("Get = (%q, %v), want ({\"n\":2}, nil)", got, err)
	}
}

func TestGetMissingIsNotFound(t *testing.T) {
	s, _ := newTestStore()
	if _, err := s.Get(context.Background(), authKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get error = %v, want ErrNotFound", err)
	}
}

func TestDelete(t *testing.T) {
	s, b := newTestStore()
	ctx := context.Background()
	if _, err := s.Put(ctx, authKey, "authSubs", []byte(`{}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}

	existed, err := s.Delete(ctx, authKey)
	if err != nil || !existed {
		t.Fatalf("Delete = (%v, %v), want (true, nil)", existed, err)
	}
	if _, err := s.Get(ctx, authKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete error = %v, want ErrNotFound", err)
	}

	// Deleting again must not write another audit-log entry.
	writes := b.Writes()
	existed, err = s.Delete(ctx, authKey)
	if err != nil || existed {
		t.Fatalf("second Delete = (%v, %v), want (false, nil)", existed, err)
	}
	if b.Writes() != writes {
		t.Errorf("second Delete wrote to the TA")
	}

	// After a delete, a Put counts as created again.
	created, err := s.Put(ctx, authKey, "authSubs", []byte(`{}`))
	if err != nil || !created {
		t.Fatalf("Put after Delete = (%v, %v), want (true, nil)", created, err)
	}
}

// A value not written by tasdk is an error, not data and not "not found".
func TestForeignValueIsBadValue(t *testing.T) {
	s, b := newTestStore()
	b.SetRaw(authKey.location(), []byte(`{"sequenceNumber":"000000000001"}`))
	if _, err := s.Get(context.Background(), authKey); !errors.Is(err, ErrBadValue) {
		t.Fatalf("Get = %v, want ErrBadValue", err)
	}
}

func TestBackendErrorIsNotNotFound(t *testing.T) {
	s, b := newTestStore()
	b.SetErr(fmt.Errorf("simulated: %w", taconn.ErrUnavailable))

	_, err := s.Get(context.Background(), authKey)
	if !errors.Is(err, taconn.ErrUnavailable) {
		t.Fatalf("Get error = %v, want taconn.ErrUnavailable", err)
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatalf("a TA outage must never look like 'not found'")
	}
}

func TestList(t *testing.T) {
	s, b := newTestStore()
	ctx := context.Background()
	put := func(name, data string) {
		t.Helper()
		if _, err := s.Put(ctx, Key{Owner: 7, Category: 0x03, Name: name}, "x", []byte(data)); err != nil {
			t.Fatalf("Put %s: %v", name, err)
		}
	}
	put("smData_20893", `{"a":1}`)
	put("smData_20893_gone", `{"a":2}`)
	put("auth", `{"k":1}`)
	if _, err := s.Delete(ctx, Key{Owner: 7, Category: 0x03, Name: "smData_20893_gone"}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// The TA's own category key; it is no tasdk envelope and must not break the list.
	b.SetRaw(taconn.Location{Owner: 7, Category: 0x03, Key: "\x00"}, []byte{0})
	if all, err := s.List(ctx, 7, 0x03, ""); err != nil || len(all) != 2 {
		t.Fatalf("List all = %v, %v; want auth and smData_20893 only", stringMap(all), err)
	}

	got, err := s.List(ctx, 7, 0x03, "smData_")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 || string(got["smData_20893"]) != `{"a":1}` {
		t.Errorf("List = %v, want smData_20893 only", stringMap(got))
	}

	// The TA lists a category without a link as empty; List must not take that as "no records".
	if got, err := s.List(ctx, 8, 0x03, ""); err != nil || len(got) != 0 {
		t.Errorf("List of a linked empty category = %v, %v; want empty, no error", stringMap(got), err)
	}
	b.Unlink(7, 0x03)
	if got, err := s.List(ctx, 7, 0x03, ""); !errors.Is(err, taconn.ErrDenied) {
		t.Errorf("List without a link = %v, %v; want ErrDenied", stringMap(got), err)
	}
}

func TestClear(t *testing.T) {
	s, b := newTestStore()
	ctx := context.Background()
	if _, err := s.Put(ctx, Key{Owner: 7, Category: 0x03, Name: "auth"}, "x", []byte(`{"k":1}`)); err != nil {
		t.Fatal(err)
	}
	b.SetRaw(taconn.Location{Owner: 7, Category: 0x03, Key: "foreign"}, []byte("not an envelope"))
	b.SetRaw(taconn.Location{Owner: 7, Category: 0x03, Key: "gone"}, []byte{})
	b.SetRaw(taconn.Location{Owner: 7, Category: 0x03, Key: "\x00"}, []byte{0})
	before := b.Writes()

	n, err := s.Clear(ctx, 7, 0x03)
	if err != nil || n != 2 {
		t.Fatalf("Clear = %d, %v; want 2 (auth, foreign), nil", n, err)
	}
	if w := b.Writes() - before; w != 2 {
		t.Errorf("Clear wrote %d values, want 2: an empty key is not written again", w)
	}
	if raw, _ := b.Read(ctx, taconn.Location{Owner: 7, Category: 0x03, Key: "\x00"}); len(raw) != 1 {
		t.Errorf("the TA's category key was changed: %q", raw)
	}
	if left, err := s.List(ctx, 7, 0x03, ""); err != nil || len(left) != 0 {
		t.Errorf("after Clear List = %v, %v; want empty", stringMap(left), err)
	}
	b.Unlink(7, 0x03)
	if _, err := s.Clear(ctx, 7, 0x03); !errors.Is(err, taconn.ErrDenied) {
		t.Errorf("Clear without a link error = %v, want ErrDenied", err)
	}
}

// Fifty goroutines each add 1. Without the per-key lock some increments would be lost.
// Run with -race to also check for data races.
func TestUpdateIsSerializedPerKey(t *testing.T) {
	s, _ := newTestStore()
	ctx := context.Background()
	const n = 50

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for range n {
		wg.Go(func() { // Go 1.25+: Add(1) + go + defer Done() in one call
			_, _, err := s.Update(ctx, authKey, "counter", func(cur []byte) ([]byte, error) {
				var c struct{ N int }
				if cur != nil {
					if err := json.Unmarshal(cur, &c); err != nil {
						return nil, err
					}
				}
				c.N++
				return json.Marshal(c)
			})
			if err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Update: %v", err)
	}

	got, err := s.Get(ctx, authKey)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != fmt.Sprintf(`{"N":%d}`, n) {
		t.Errorf("counter = %s, want %d: updates were lost", got, n)
	}
	if size := s.locks.Size(); size != 0 {
		t.Errorf("%d lock entries left over, want 0", size)
	}
}

func TestUpdateErrorWritesNothing(t *testing.T) {
	s, b := newTestStore()
	boom := errors.New("patch failed")
	_, _, err := s.Update(context.Background(), authKey, "x", func([]byte) ([]byte, error) { return nil, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("Update error = %v, want %v", err, boom)
	}
	if b.Writes() != 0 {
		t.Errorf("Update wrote %d times after the function failed", b.Writes())
	}
}

func TestPutRejectsInvalidJSON(t *testing.T) {
	s, b := newTestStore()
	if _, err := s.Put(context.Background(), authKey, "x", []byte("{nope")); !errors.Is(err, ErrBadValue) {
		t.Fatalf("Put error = %v, want ErrBadValue", err)
	}
	if b.Writes() != 0 {
		t.Errorf("invalid data was written")
	}
}

func stringMap(m map[string][]byte) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = string(v)
	}
	return out
}

// Every TA write is a permanent audit-log entry: writing the same data again must not write.
func TestUnchangedDataIsNotWritten(t *testing.T) {
	ctx := context.Background()
	s, b := newTestStore()
	if _, err := s.Put(ctx, authKey, "authSubs", []byte(`{"a":1,"b":{"c":"x"}}`)); err != nil {
		t.Fatal(err)
	}
	writes := b.Writes()

	// Same data, other key order and spacing.
	created, err := s.Put(ctx, authKey, "authSubs", []byte(`{ "b": {"c":"x"}, "a": 1 }`))
	if err != nil || created {
		t.Fatalf("Put same data = (%v, %v), want (false, nil)", created, err)
	}
	before, after, err := s.Update(ctx, authKey, "authSubs", func(cur []byte) ([]byte, error) { return cur, nil })
	if err != nil || string(before) != string(after) {
		t.Fatalf("Update unchanged = (%s, %s, %v)", before, after, err)
	}
	if b.Writes() != writes {
		t.Errorf("unchanged Put/Update wrote %d times, want 0", b.Writes()-writes)
	}

	// A real change, or the same data under another type, is written.
	for _, w := range []struct{ typ, data string }{{"authSubs", `{"a":2,"b":{"c":"x"}}`}, {"other", `{"a":2,"b":{"c":"x"}}`}} {
		if _, err := s.Put(ctx, authKey, w.typ, []byte(w.data)); err != nil {
			t.Fatal(err)
		}
		writes++
	}
	if b.Writes() != writes {
		t.Errorf("changed Puts: %d writes, want %d", b.Writes(), writes)
	}
}

func TestUpdateReturningNilWritesNothing(t *testing.T) {
	s, b := newTestStore()
	before, after, err := s.Update(context.Background(), authKey, "x", func([]byte) ([]byte, error) { return nil, nil })
	if err != nil || before != nil || after != nil || b.Writes() != 0 {
		t.Errorf("Update(nil) = (%q, %q, %v), %d writes; want nothing", before, after, err, b.Writes())
	}
}
