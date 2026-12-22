package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/internal/redact"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

// The GPSI index maps a GPSI (e.g. "msisdn-0900000000") to the SUPI of its subscriber.
// It has no cache: only identity queries use it (webconsole, UDR identity data), not
// every Nudr request, and a stale GPSI answer would point to the wrong subscriber.

const gpsiEntryType = "gpsiEntry"

// maxGPSILen bounds the index key; real GPSIs (msisdn-, extid-) are far shorter.
const maxGPSILen = 256

type gpsiEntry struct {
	SUPI string `json:"supi"`
}

func (d *Directory) gpsiKey(gpsi string) tastore.Key {
	return tastore.Key{Owner: d.owner, Category: schema.CatPhonebook, Name: schema.GPSIKey(gpsi)}
}

// CheckGPSI refuses a GPSI that cannot be an index key: empty, with surrounding spaces,
// or too long.
func CheckGPSI(gpsi string) error {
	if gpsi == "" || strings.TrimSpace(gpsi) != gpsi || len(gpsi) > maxGPSILen {
		return fmt.Errorf("%w: invalid GPSI", ErrBadEntry)
	}
	return nil
}

// LookupGPSI returns the SUPI that gpsi belongs to, or an error that wraps ErrNotFound.
func (d *Directory) LookupGPSI(ctx context.Context, gpsi string) (string, error) {
	if err := CheckGPSI(gpsi); err != nil {
		return "", fmt.Errorf("directory lookup gpsi: %w", ErrNotFound)
	}
	data, err := d.store.Get(ctx, d.gpsiKey(gpsi))
	if err != nil {
		return "", fmt.Errorf("directory lookup gpsi: %w", redact.As(err, gpsi, "<gpsi>"))
	}
	supi, err := decodeGPSIEntry(data)
	if err != nil {
		return "", fmt.Errorf("directory lookup gpsi: %w", err)
	}
	return supi, nil
}

// RegisterGPSI maps gpsi to supi. If gpsi already belongs to supi, nothing is written.
// If it belongs to another subscriber, it fails with ErrGPSITaken and writes nothing.
// (The check is atomic only within this process, like Register.)
func (d *Directory) RegisterGPSI(ctx context.Context, gpsi, supi string) error {
	if err := CheckGPSI(gpsi); err != nil {
		return fmt.Errorf("directory register gpsi: %w", err)
	}
	if strings.TrimSpace(supi) == "" {
		return fmt.Errorf("directory register gpsi: %w: empty SUPI", ErrBadEntry)
	}
	data, err := json.Marshal(gpsiEntry{SUPI: supi})
	if err != nil {
		return fmt.Errorf("directory register gpsi: %w", err)
	}
	_, _, err = d.store.Update(ctx, d.gpsiKey(gpsi), gpsiEntryType, func(current []byte) ([]byte, error) {
		if current == nil {
			return data, nil
		}
		owner, err := decodeGPSIEntry(current)
		if err != nil {
			return nil, err
		}
		if owner != supi {
			return nil, ErrGPSITaken
		}
		return nil, nil // already mapped to supi: write nothing
	})
	if err != nil {
		return fmt.Errorf("directory register gpsi: %w", redact.As(hideSUPI(err, supi), gpsi, "<gpsi>"))
	}
	return nil
}

// RemoveGPSI removes the index entry of gpsi if it belongs to supi. A missing entry, or
// one of another subscriber, is left as it is and is not an error.
func (d *Directory) RemoveGPSI(ctx context.Context, gpsi, supi string) error {
	if CheckGPSI(gpsi) != nil {
		return nil // such an entry cannot exist
	}
	got, err := d.LookupGPSI(ctx, gpsi)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("directory remove gpsi: %w", err)
	}
	if got != supi {
		return nil
	}
	if _, err := d.store.Delete(ctx, d.gpsiKey(gpsi)); err != nil {
		return fmt.Errorf("directory remove gpsi: %w", redact.As(err, gpsi, "<gpsi>"))
	}
	return nil
}

// RemoveOtherGPSIs removes every index entry of supi except keep ("" = all of them).
//
// shortcut: it lists the whole phonebook category, fine while only the webconsole calls it
// (one subscriber edit or delete); add a SUPI -> GPSI key if that gets slow.
func (d *Directory) RemoveOtherGPSIs(ctx context.Context, supi, keep string) error {
	records, err := d.store.List(ctx, d.owner, schema.CatPhonebook, schema.GPSIPrefix)
	if err != nil {
		return fmt.Errorf("directory remove gpsis: %w", err)
	}
	for name, data := range records {
		gpsi := strings.TrimPrefix(name, schema.GPSIPrefix)
		got, err := decodeGPSIEntry(data)
		if err != nil {
			return fmt.Errorf("directory remove gpsis: %w", err)
		}
		if got != supi || gpsi == keep {
			continue
		}
		if err := d.RemoveGPSI(ctx, gpsi, supi); err != nil {
			return err
		}
	}
	return nil
}

func decodeGPSIEntry(data []byte) (string, error) {
	var e gpsiEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return "", fmt.Errorf("%w: gpsi entry: %w", ErrBadEntry, err)
	}
	if e.SUPI == "" {
		return "", fmt.Errorf("%w: gpsi entry without SUPI", ErrBadEntry)
	}
	return e.SUPI, nil
}
