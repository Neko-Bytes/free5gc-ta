//go:build interop

// Package interop checks that a REAL trust anchor behaves the way tasdk assumes.
//
// The build tag above keeps these tests out of a normal `go test ./...`. Run them with:
//
//	cd trust-anchor && docker compose up -d        # TA legacy listener on 127.0.0.1:9000
//	cd free5gc/tasdk && go test -tags=interop -count=1 -v ./interop/
//
// Environment: TA_ADDR (default 127.0.0.1:9000), TA_ADMIN_OWNER (default 1).
//
// Side effects: every run creates one new TA owner and writes a few values into a test
// category (0x7f). The TA cannot delete them; they stay in its audit log. No phonebook
// entries are written, so the webconsole's subscriber list is not affected.
package interop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

const testCategory byte = 0x7f // own category of the admin owner, used only by these tests

func dial(t *testing.T) *taconn.Conn {
	t.Helper()
	addr := os.Getenv("TA_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9000"
	}
	owner := uint64(1)
	if s := os.Getenv("TA_ADMIN_OWNER"); s != "" {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			t.Fatalf("TA_ADMIN_OWNER: %v", err)
		}
		owner = v
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := taconn.DialWithRetry(ctx, taconn.Config{Addr: addr, Auth: taconn.LegacyAuth{OwnerID: owner}},
		time.Second, func(n int, err error) { t.Logf("dial attempt %d: %v", n, err) })
	if err != nil {
		t.Fatalf("cannot reach the TA at %s (is `docker compose up` running?): %v", addr, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func unique(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

// Assumption 1: a key that was never written reads as empty bytes, not as an error.
func TestMissingKeyReadsEmpty(t *testing.T) {
	c := dial(t)
	got, err := c.Read(context.Background(), taconn.Location{Owner: c.OwnerID(), Category: testCategory, Key: unique("never-written")})
	if err != nil {
		t.Fatalf("Read missing key: %v (tastore expects empty bytes and no error)", err)
	}
	if len(got) != 0 {
		t.Fatalf("Read missing key = %q, want empty", got)
	}
}

// Assumption 2: write then read in the caller's own category returns the same bytes.
func TestWriteReadOwnCategory(t *testing.T) {
	c := dial(t)
	ctx := context.Background()
	loc := taconn.Location{Owner: c.OwnerID(), Category: testCategory, Key: unique("roundtrip")}
	if err := c.Write(ctx, loc, []byte(`{"hello":"ta"}`)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := c.Read(ctx, loc)
	if err != nil || string(got) != `{"hello":"ta"}` {
		t.Fatalf("Read = (%q, %v)", got, err)
	}
}

// Assumption 3: tastore's envelope, tombstone and list work on the real TA.
func TestStoreOnRealTA(t *testing.T) {
	c := dial(t)
	s := tastore.New(c)
	ctx := context.Background()
	prefix := unique("store") + "/"
	k := tastore.Key{Owner: c.OwnerID(), Category: testCategory, Name: prefix + "a"}

	if created, err := s.Put(ctx, k, "test", []byte(`{"n":1}`)); err != nil || !created {
		t.Fatalf("Put = (%v, %v), want (true, nil)", created, err)
	}
	if got, err := s.Get(ctx, k); err != nil || string(got) != `{"n":1}` {
		t.Fatalf("Get = (%q, %v)", got, err)
	}
	list, err := s.List(ctx, c.OwnerID(), testCategory, prefix)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = (%v, %v), want 1 record", list, err)
	}
	if existed, err := s.Delete(ctx, k); err != nil || !existed {
		t.Fatalf("Delete = (%v, %v)", existed, err)
	}
	if _, err := s.Get(ctx, k); !errors.Is(err, tastore.ErrNotFound) {
		t.Fatalf("Get after Delete error = %v, want ErrNotFound", err)
	}
}

// Assumption 4: after AddOwner, the admin can write into the new owner's subscription
// category through the admin link. The TA builds links in the background, so the first
// writes may be refused for a short time (TA guide, step 2).
func TestAdminLinkToNewOwner(t *testing.T) {
	c := dial(t)
	ctx := context.Background()
	owner, err := c.AddOwner(ctx)
	if err != nil {
		t.Fatalf("AddOwner: %v", err)
	}
	t.Logf("new owner %d", owner)

	loc := taconn.Location{Owner: owner, Category: schema.CatSubscriptionData, Key: "interop-probe"}
	start := time.Now()
	deadline := start.Add(5 * time.Second)
	for {
		err = c.Write(ctx, loc, []byte(`{"probe":true}`))
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("admin write into owner %d category 3 still fails after 5 s: %v", owner, err)
	}
	t.Logf("admin link usable after %v", time.Since(start).Round(time.Millisecond))

	got, err := c.Read(ctx, loc)
	if err != nil || string(got) != `{"probe":true}` {
		t.Fatalf("admin read back = (%q, %v)", got, err)
	}
}

// Assumption 5: reading a category the caller has NO link to fails with PERMISSION_DENIED.
//
// This matters: if the TA answered with an empty value instead (as one comment in
// trust_anchor.proto says), tastore would report "not found" for "no access", and UDR
// would answer 404 instead of 500. If this test fails, tell the TA team and change
// tastore before relying on it.
func TestNoLinkIsDenied(t *testing.T) {
	c := dial(t)
	ctx := context.Background()
	owner, err := c.AddOwner(ctx)
	if err != nil {
		t.Fatalf("AddOwner: %v", err)
	}
	// Category 0 of another owner: the admin has no link to it (TA config admin categories are 1-4).
	got, err := c.Read(ctx, taconn.Location{Owner: owner, Category: schema.CatDefault, Key: "webAuth"})
	switch {
	case errors.Is(err, taconn.ErrDenied):
		// expected
	case err == nil:
		t.Fatalf("read without link returned %q and no error: 'no access' looks like 'not found'", got)
	default:
		t.Fatalf("read without link: error = %v, want taconn.ErrDenied", err)
	}
}
