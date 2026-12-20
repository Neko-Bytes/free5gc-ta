//go:build interop

package interop

// mTLS checks against the TA's mTLS listener (plan phase 9, taconn.MTLSAuth), following
// the checklist in trust-anchor/docs/mtls-clients.md.
//
// Environment: TA_MTLS_ADDR (default 127.0.0.1:9443) and TA_DID, the TA's did:key. The
// TA logs it at start-up:
//
//	docker logs trust-anchor 2>&1 | grep 'mTLS listener'
//
// Without TA_DID these tests are skipped. Side effects: every run binds one fresh key to
// a new TA owner and writes one value into its category 0x7f.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// testCategory is a category of the client's own owner, unused by the core.
const testCategory = 0x7f

func unique(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func mtlsConfig(t *testing.T, key ed25519.PrivateKey, taDID string) taconn.Config {
	t.Helper()
	addr := os.Getenv("TA_MTLS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9443"
	}
	return taconn.Config{Addr: addr, Auth: taconn.MTLSAuth{Key: key, TADID: taDID}, CallTimeout: 5 * time.Second}
}

func taDID(t *testing.T) string {
	t.Helper()
	did := os.Getenv("TA_DID")
	if did == "" {
		t.Skip("TA_DID not set (see the header of mtls_test.go)")
	}
	return did
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Checklist: add_owner twice with the same key gives the same owner, and the connection
// then acts as that owner.
func TestMTLSSameKeySameOwner(t *testing.T) {
	did := taDID(t)
	key := newKey(t)
	ctx := context.Background()

	c1, err := taconn.Dial(ctx, mtlsConfig(t, key, did))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c1.Close() })
	c2, err := taconn.Dial(ctx, mtlsConfig(t, key, did))
	if err != nil {
		t.Fatalf("second Dial: %v", err)
	}
	t.Cleanup(func() { _ = c2.Close() })
	if c1.OwnerID() != c2.OwnerID() {
		t.Fatalf("owners %d and %d for one key", c1.OwnerID(), c2.OwnerID())
	}
	t.Logf("client %s is owner %d at TA %s",
		taconn.DIDKey(key.Public().(ed25519.PublicKey)), c1.OwnerID(), c1.TaID())

	loc := taconn.Location{Owner: c1.OwnerID(), Category: testCategory, Key: unique("mtls")}
	if err := c1.Write(ctx, loc, []byte(`{"via":"mtls"}`)); err != nil {
		t.Fatalf("Write own category: %v", err)
	}
	got, err := c2.Read(ctx, loc)
	if err != nil || string(got) != `{"via":"mtls"}` {
		t.Fatalf("Read on the second connection = (%q, %v)", got, err)
	}
}

// Checklist: expecting another TA DID, the client rejects the TA's certificate.
func TestMTLSRejectsUnexpectedTADID(t *testing.T) {
	taDID(t)
	other := taconn.DIDKey(newKey(t).Public().(ed25519.PublicKey))
	_, err := taconn.Dial(context.Background(), mtlsConfig(t, newKey(t), other))
	if !errors.Is(err, taconn.ErrUnavailable) {
		t.Fatalf("Dial expecting %s: err = %v, want a failed handshake (ErrUnavailable)", other, err)
	}
	t.Logf("rejected as expected: %v", err)
}
