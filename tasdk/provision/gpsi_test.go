package provision

import (
	"context"
	"errors"
	"testing"
)

func gpsiPtr(s string) *string { return &s }

func withGPSI(g string) Data {
	d := sample()
	d.GPSI = gpsiPtr(g)
	return d
}

func lookupGPSI(t *testing.T, p *Provisioner, g string) string {
	t.Helper()
	s, err := p.LookupGPSI(context.Background(), g)
	if errors.Is(err, ErrNotFound) {
		return ""
	}
	if err != nil {
		t.Fatalf("LookupGPSI(%s): %v", g, err)
	}
	return s.SUPI
}

func TestGPSIFollowsCreatePutDelete(t *testing.T) {
	p, _, _ := newTest(t)
	ctx := context.Background()
	const a, b = "msisdn-0900000001", "msisdn-0900000002"

	if _, err := p.Create(ctx, "imsi-1", withGPSI(a)); err != nil {
		t.Fatal(err)
	}
	s, _ := p.Lookup(ctx, "imsi-1")
	if g, err := s.GPSI(ctx); err != nil || g != a || lookupGPSI(t, p, a) != "imsi-1" {
		t.Fatalf("after Create: GPSI %q (%v), index -> %q", g, err, lookupGPSI(t, p, a))
	}

	// Put without a GPSI (nil) keeps it.
	if _, err := p.Put(ctx, "imsi-1", sample()); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GPSI(ctx); g != a {
		t.Errorf("Put with GPSI nil changed the GPSI to %q", g)
	}

	// Put with a new GPSI moves it: the old one is free afterwards.
	if _, err := p.Put(ctx, "imsi-1", withGPSI(b)); err != nil {
		t.Fatal(err)
	}
	if lookupGPSI(t, p, a) != "" || lookupGPSI(t, p, b) != "imsi-1" {
		t.Errorf("after the GPSI change: %s -> %q, %s -> %q", a, lookupGPSI(t, p, a), b, lookupGPSI(t, p, b))
	}

	// Put with "" removes it.
	if _, err := p.Put(ctx, "imsi-1", withGPSI("")); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GPSI(ctx); g != "" || lookupGPSI(t, p, b) != "" {
		t.Errorf("after Put with no GPSI: record %q, index -> %q", g, lookupGPSI(t, p, b))
	}

	// Delete frees the GPSI.
	if _, err := p.Put(ctx, "imsi-1", withGPSI(a)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Delete(ctx, "imsi-1"); err != nil {
		t.Fatal(err)
	}
	if lookupGPSI(t, p, a) != "" {
		t.Error("Delete left the GPSI index entry")
	}
	if _, err := p.Create(ctx, "imsi-2", withGPSI(a)); err != nil {
		t.Errorf("GPSI of a deleted subscriber cannot be reused: %v", err)
	}
}

// A GPSI of another subscriber costs no owner and writes nothing, on Create and Put.
func TestGPSITakenWritesNothing(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	const g = "msisdn-0900000001"
	if _, err := p.Create(ctx, "imsi-1", withGPSI(g)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Create(ctx, "imsi-2", sample()); err != nil {
		t.Fatal(err)
	}
	owners, writes := ta.nextOwner, ta.Writes()

	if _, err := p.Create(ctx, "imsi-3", withGPSI(g)); !errors.Is(err, ErrGPSITaken) {
		t.Errorf("Create: %v, want ErrGPSITaken", err)
	}
	if _, err := p.Put(ctx, "imsi-2", withGPSI(g)); !errors.Is(err, ErrGPSITaken) {
		t.Errorf("Put: %v, want ErrGPSITaken", err)
	}
	if ta.nextOwner != owners || ta.Writes() != writes {
		t.Errorf("refused GPSI: owners %d -> %d, writes %d -> %d", owners, ta.nextOwner, writes, ta.Writes())
	}
	if _, err := p.Put(ctx, "imsi-2", withGPSI(" bad")); !errors.Is(err, ErrBadData) {
		t.Errorf("invalid GPSI: %v, want ErrBadData", err)
	}
}

func TestCreateWithoutGPSIWritesNoIdentity(t *testing.T) {
	p, _, _ := newTest(t)
	ctx := context.Background()
	if _, err := p.Create(ctx, "imsi-1", withGPSI("")); err != nil {
		t.Fatal(err)
	}
	s, _ := p.Lookup(ctx, "imsi-1")
	if _, err := s.Get(ctx, identityColl, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("identity record for a subscriber without GPSI: %v", err)
	}
}

// A Put that fails after it claimed the new GPSI must not block a GPSI for ever: a retry
// or a delete releases every entry of the subscriber.
func TestFailedPutDoesNotBlockGPSI(t *testing.T) {
	const a, b = "msisdn-0900000001", "msisdn-0900000002"
	setup := func(t *testing.T) *Provisioner {
		p, ta, _ := newTest(t)
		if _, err := p.Create(context.Background(), "imsi-1", withGPSI(a)); err != nil {
			t.Fatal(err)
		}
		ta.failWrite = "identityData"
		if _, err := p.Put(context.Background(), "imsi-1", withGPSI(b)); err == nil {
			t.Fatal("Put succeeded, want a TA failure")
		}
		ta.failWrite = ""
		return p
	}
	t.Run("delete frees both", func(t *testing.T) {
		p := setup(t)
		if _, err := p.Delete(context.Background(), "imsi-1"); err != nil {
			t.Fatal(err)
		}
		for _, g := range []string{a, b} {
			if _, err := p.dir.LookupGPSI(context.Background(), g); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s still in the index: %v", g, err)
			}
		}
	})
	t.Run("retry frees the old one", func(t *testing.T) {
		p := setup(t)
		if _, err := p.Put(context.Background(), "imsi-1", withGPSI(b)); err != nil {
			t.Fatal(err)
		}
		if lookupGPSI(t, p, a) != "" || lookupGPSI(t, p, b) != "imsi-1" {
			t.Errorf("index: %s -> %q, %s -> %q", a, lookupGPSI(t, p, a), b, lookupGPSI(t, p, b))
		}
	})
}

// A GPSI is not a SUPI: Put by GPSI must not create a second subscriber.
func TestGPSIAsSUPIIsRefused(t *testing.T) {
	p, ta, _ := newTest(t)
	owners := ta.nextOwner
	for _, id := range []string{"msisdn-0900000001", "extid-a@b.c"} {
		if _, err := p.Put(context.Background(), id, sample()); !errors.Is(err, ErrBadData) {
			t.Errorf("Put(%s): %v, want ErrBadData", id, err)
		}
	}
	if ta.nextOwner != owners {
		t.Error("a GPSI as SUPI cost an owner")
	}
}
