package directory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// Watcher follows the writes to one category (taconn.Conn.WatchCategory).
type Watcher interface {
	WatchCategory(ctx context.Context, owner uint64, category byte, onSubscribed func(), onWrite func(key string)) error
}

var _ Watcher = (*taconn.Conn)(nil)

// Watch keeps the cache in step with the phonebook in the TA, also across processes:
// every phonebook write (the webconsole's register or remove) drops that SUPI from the
// cache at once, instead of after the TTL (decisions D24). It blocks until ctx ends or
// the TA refuses the subscription for good; run it in its own goroutine.
//
// Whenever no subscription is active, missed writes are possible, so the whole cache is
// dropped when a subscription starts and when it ends. The TTL stays as the last guard:
// the TA delivers on a best-effort basis. onRetry, if not nil, gets each error after
// which Watch subscribes again (after retry).
func (d *Directory) Watch(ctx context.Context, w Watcher, retry time.Duration, onRetry func(err error)) error {
	if retry <= 0 {
		return fmt.Errorf("directory watch: %w: retry interval must be > 0", taconn.ErrInvalidConfig)
	}
	for {
		err := w.WatchCategory(ctx, d.owner, schema.CatPhonebook, d.ForgetAll, d.forgetKey)
		d.ForgetAll()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Waiting does not help: a revoked key, a refused or wrong request.
		if errors.Is(err, taconn.ErrUnauthenticated) || errors.Is(err, taconn.ErrInvalidArgument) ||
			errors.Is(err, taconn.ErrInvalidConfig) {
			return fmt.Errorf("directory watch: %w", err)
		}
		if onRetry != nil {
			onRetry(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retry):
		}
	}
}

// forgetKey drops the cached entry of a written phonebook key; other keys of the
// category (the GPSI index) are not cached.
func (d *Directory) forgetKey(key string) {
	if supi, ok := strings.CutPrefix(key, schema.PhonebookPrefix); ok {
		d.Forget(supi)
	}
}

// ForgetAll drops the whole cache. Lookups that are reading from the TA at this moment
// do not cache their answer.
func (d *Directory) ForgetAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.cache)
	d.gen++
}

// StartWatch runs Watch in its own goroutine. log, if not nil, gets each retry error and
// the error that ends the watch for good. stop cancels the watch and waits until it ended.
func (d *Directory) StartWatch(w Watcher, retry time.Duration, log func(err error)) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := d.Watch(ctx, w, retry, log)
		if log != nil && ctx.Err() == nil {
			log(fmt.Errorf("phonebook watch stopped, the cache falls back to its TTL: %w", err))
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
