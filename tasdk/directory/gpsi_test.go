package directory

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

const testGPSI = "msisdn-0900000001"

func TestGPSIRegisterLookupRemove(t *testing.T) {
	d, b, _ := newTestDirectory(Options{})
	ctx := context.Background()

	if _, err := d.LookupGPSI(ctx, testGPSI); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupGPSI before register: %v, want ErrNotFound", err)
	}
	if err := d.RegisterGPSI(ctx, testGPSI, "imsi-1"); err != nil {
		t.Fatal(err)
	}
	writes := b.Writes()
	if err := d.RegisterGPSI(ctx, testGPSI, "imsi-1"); err != nil {
		t.Fatalf("register same mapping again: %v", err)
	}
	if b.Writes() != writes {
		t.Errorf("same mapping written again (%d writes, want %d)", b.Writes(), writes)
	}
	if got, err := d.LookupGPSI(ctx, testGPSI); err != nil || got != "imsi-1" {
		t.Fatalf("LookupGPSI = (%q, %v), want imsi-1", got, err)
	}

	// Another subscriber cannot take it, and cannot remove it.
	if err := d.RegisterGPSI(ctx, testGPSI, "imsi-2"); !errors.Is(err, ErrGPSITaken) {
		t.Errorf("register for imsi-2: %v, want ErrGPSITaken", err)
	}
	if err := d.RemoveGPSI(ctx, testGPSI, "imsi-2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.LookupGPSI(ctx, testGPSI); got != "imsi-1" {
		t.Errorf("RemoveGPSI by another subscriber removed the entry")
	}

	if err := d.RemoveGPSI(ctx, testGPSI, "imsi-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LookupGPSI(ctx, testGPSI); !errors.Is(err, ErrNotFound) {
		t.Errorf("after RemoveGPSI: %v, want ErrNotFound", err)
	}
	if err := d.RemoveGPSI(ctx, testGPSI, "imsi-1"); err != nil {
		t.Errorf("removing a missing entry: %v", err)
	}

	// The GPSI index is not part of the phonebook list.
	if err := d.RegisterGPSI(ctx, testGPSI, "imsi-1"); err != nil {
		t.Fatal(err)
	}
	if l, err := d.List(ctx); err != nil || len(l) != 0 {
		t.Errorf("List = (%v, %v), want no subscribers", l, err)
	}
}

func TestGPSIBadInput(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	ctx := context.Background()
	for name, g := range map[string]string{"empty": "", "spaces": " msisdn-1", "long": strings.Repeat("9", maxGPSILen+1)} {
		t.Run(name, func(t *testing.T) {
			if err := d.RegisterGPSI(ctx, g, "imsi-1"); !errors.Is(err, ErrBadEntry) {
				t.Errorf("RegisterGPSI: %v, want ErrBadEntry", err)
			}
			if _, err := d.LookupGPSI(ctx, g); !errors.Is(err, ErrNotFound) {
				t.Errorf("LookupGPSI: %v, want ErrNotFound", err)
			}
		})
	}
	if err := d.RegisterGPSI(ctx, testGPSI, ""); !errors.Is(err, ErrBadEntry) {
		t.Errorf("empty SUPI: %v, want ErrBadEntry", err)
	}
}

// Two subscribers claim one GPSI at the same time: exactly one wins.
func TestGPSIParallelRegisterOneWinner(t *testing.T) {
	d, _, _ := newTestDirectory(Options{})
	ctx := context.Background()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d.RegisterGPSI(ctx, testGPSI, "imsi-"+string(rune('a'+i))) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("%d subscribers got the GPSI, want 1", wins.Load())
	}
}

func TestGPSIErrorsDoNotContainIdentifiers(t *testing.T) {
	d, b, _ := newTestDirectory(Options{})
	ctx := context.Background()
	b.SetErr(taconn.ErrUnavailable)
	for name, err := range map[string]error{
		"lookup":   func() error { _, e := d.LookupGPSI(ctx, testGPSI); return e }(),
		"register": d.RegisterGPSI(ctx, testGPSI, "imsi-208930000000001"),
	} {
		if err == nil || strings.Contains(err.Error(), testGPSI) || strings.Contains(err.Error(), "imsi-208930000000001") {
			t.Errorf("%s: error %v contains an identifier", name, err)
		}
		if !errors.Is(err, taconn.ErrUnavailable) {
			t.Errorf("%s: %v does not wrap ErrUnavailable", name, err)
		}
	}
}
