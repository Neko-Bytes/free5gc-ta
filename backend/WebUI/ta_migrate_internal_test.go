package WebUI

import (
	"context"
	"errors"
	"testing"
)

type fakeLegacy struct {
	rowList []legacyRow
	marks   map[string]bool
	readErr error
}

func (f *fakeLegacy) rows() ([]legacyRow, error) { return f.rowList, f.readErr }
func (f *fakeLegacy) subscriber(ueId, plmn string) (*SubsData, error) {
	s := sampleSubs()
	s.AccessAndMobilitySubscriptionData.Gpsis = nil // no GPSI clashes between test subscribers
	return s, nil
}

func (f *fakeLegacy) migrated(ueId, plmn string) (bool, error) {
	return f.marks[subsKey(ueId, plmn)], nil
}

func (f *fakeLegacy) markMigrated(ueId, plmn string) error {
	f.marks[subsKey(ueId, plmn)] = true
	return nil
}

func subsKey(ueId, plmn string) string { return ueId + "/" + plmn }

func TestMigrate(t *testing.T) {
	useTestTA(t)
	ctx := context.Background()
	const ueTA, ueOld, ueMarked = "imsi-208930000000001", "imsi-208930000000002", "imsi-208930000000003"
	if err := TaSaveSubscriber(ctx, ueTA, "20893", sampleSubs(), true, ""); err != nil {
		t.Fatal(err)
	}
	src := &fakeLegacy{
		rowList: []legacyRow{
			{ueTA, "20893", "A"},  // in the TA already: not touched
			{ueOld, "20894", "B"}, // two PLMNs of one MongoDB-only subscriber
			{ueOld, "20893", "B"},
			{ueMarked, "20893", "B"}, // migrated earlier, deleted in the TA since
		},
		marks: map[string]bool{subsKey(ueMarked, "20893"): true},
	}

	dry, err := migrate(ctx, src, true)
	if err != nil || dry != (MigrationReport{Copied: 2, InTA: 1, Skipped: 1}) {
		t.Fatalf("dry run = (%+v, %v)", dry, err)
	}
	if _, err = ownerOf(ctx, ueOld); err == nil {
		t.Fatal("the dry run wrote to the TA")
	}

	rep, err := migrate(ctx, src, false)
	if err != nil || rep != (MigrationReport{Copied: 2, InTA: 1, Skipped: 1}) {
		t.Fatalf("migrate = (%+v, %v)", rep, err)
	}
	rows, err := taListRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[subsKey(r.UeId, r.PlmnID)] = r.tenantId
	}
	want := map[string]string{subsKey(ueTA, "20893"): "", subsKey(ueOld, "20893"): "B", subsKey(ueOld, "20894"): "B"}
	if len(got) != len(want) {
		t.Fatalf("TA rows = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("row %s: tenant %q, want %q", k, got[k], v)
		}
	}

	// A second run copies nothing: everything is in the TA or marked.
	again, err := migrate(ctx, src, false)
	if err != nil || again.Copied != 0 {
		t.Errorf("second run = (%+v, %v), want nothing copied", again, err)
	}
}

func TestMigrateStopsWhenMongoFails(t *testing.T) {
	useTestTA(t)
	src := &fakeLegacy{readErr: errors.New("mongo down"), marks: map[string]bool{}}
	if _, err := migrate(context.Background(), src, false); err == nil {
		t.Error("a MongoDB read error was ignored")
	}
}
