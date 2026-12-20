package directory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// scriptWatcher runs one step per WatchCategory call; the last step repeats.
type scriptWatcher struct {
	steps []func(onSubscribed func(), onWrite func(string)) error
	calls int
}

func (w *scriptWatcher) WatchCategory(_ context.Context, owner uint64, category byte,
	onSubscribed func(), onWrite func(string),
) error {
	if category != schema.CatPhonebook || owner != core {
		return fmt.Errorf("watched owner %d cat %#x", owner, category)
	}
	i := min(w.calls, len(w.steps)-1)
	w.calls++
	return w.steps[i](onSubscribed, onWrite)
}

func TestWatch(t *testing.T) {
	revoked := fmt.Errorf("simulated: %w", taconn.ErrUnauthenticated)
	for name, tc := range map[string]struct {
		steps     []func(func(), func(string)) error
		wantCalls int
	}{
		"write forgets the SUPI": {steps: []func(func(), func(string)) error{
			func(sub func(), w func(string)) error {
				sub()
				w("gpsi-map/x")
				w(schema.PhonebookKey(supi))
				return revoked
			},
		}, wantCalls: 1},
		"stream end subscribes again": {steps: []func(func(), func(string)) error{
			func(sub func(), _ func(string)) error {
				sub()
				return fmt.Errorf("simulated: %w", taconn.ErrUnavailable)
			},
			func(func(), func(string)) error { return revoked },
		}, wantCalls: 2},
	} {
		t.Run(name, func(t *testing.T) {
			d, b, _ := newTestDirectory(Options{})
			ctx := context.Background()
			if err := d.Register(ctx, supi, Entry{OwnerID: 42}); err != nil {
				t.Fatalf("Register: %v", err)
			}
			// The webconsole re-provisions the subscriber with a new owner.
			b.SetRaw(phonebookLoc(supi), []byte(`{"tasdk":1,"t":"phonebookEntry","d":{"ownerId":77}}`))

			w := &scriptWatcher{steps: tc.steps}
			retries := 0
			err := d.Watch(ctx, w, time.Millisecond, func(error) { retries++ })
			if !errors.Is(err, taconn.ErrUnauthenticated) {
				t.Fatalf("Watch = %v, want it to stop on ErrUnauthenticated", err)
			}
			if w.calls != tc.wantCalls || retries != tc.wantCalls-1 {
				t.Fatalf("calls = %d, retries = %d, want %d calls", w.calls, retries, tc.wantCalls)
			}
			if e, _ := d.Lookup(ctx, supi); e.OwnerID != 77 {
				t.Fatalf("owner after Watch = %d, want 77 (cache dropped)", e.OwnerID)
			}
		})
	}
}

func TestWatchStopsWithContext(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	ctx, cancel := context.WithCancel(context.Background())
	w := &scriptWatcher{steps: []func(func(), func(string)) error{
		func(func(), func(string)) error { cancel(); return context.Canceled },
	}}
	if err := d.Watch(ctx, w, time.Hour, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch = %v, want context.Canceled", err)
	}
}
