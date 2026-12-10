package WebUI

// One-off copy of the subscribers that exist only in MongoDB into the trust anchor
// (decisions D37). Run it with "webconsole --migrate-mongo-to-ta [--dry-run]".
//
// Rules:
//   - A subscriber that is in the TA already is skipped: the TA is the newer copy.
//   - The rows of one subscriber (one per PLMN) are copied together: Create with the
//     first PLMN, Put for the others.
//   - Each copied row gets a marker in MongoDB (taMigrationColl). A later run skips every
//     row of a subscriber with a marker, so a subscriber deleted in the TA after the
//     migration does not come back from its old MongoDB rows.
//   - MongoDB rows are not changed or deleted: they stay as a backup.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/util/mongoapi"
	"github.com/free5gc/webconsole/backend/logger"
)

const taMigrationColl = "webconsole.taMigration"

// MigrationReport counts subscriber rows (one per subscriber and PLMN).
type MigrationReport struct {
	Copied  int // copied to the TA (or, in a dry run, would be)
	InTA    int // skipped: the subscriber was in the TA already
	Skipped int // skipped: copied by an earlier run
	Failed  int
}

type legacyRow struct {
	ueId, plmn, tenantId string
}

// legacySource is MongoDB for the migration; tests use a fake.
type legacySource interface {
	rows() ([]legacyRow, error)
	subscriber(ueId, plmn string) (*SubsData, error)
	migrated(ueId, plmn string) (bool, error)
	markMigrated(ueId, plmn string) error
}

// MigrateMongoToTA copies the MongoDB-only subscribers into the TA. The TA must be
// connected (SetTrustAnchor) and MongoDB set up (mongoapi.SetMongoDB).
func MigrateMongoToTA(ctx context.Context, dryRun bool) (MigrationReport, error) {
	return migrate(ctx, mongoLegacy{}, dryRun)
}

func migrate(ctx context.Context, src legacySource, dryRun bool) (MigrationReport, error) {
	var rep MigrationReport
	p, err := trustAnchor()
	if err != nil {
		return rep, err
	}
	rows, err := src.rows()
	if err != nil {
		return rep, fmt.Errorf("read MongoDB: %w", err)
	}
	byUe := map[string][]legacyRow{}
	for _, r := range rows {
		byUe[r.ueId] = append(byUe[r.ueId], r)
	}
	for _, ue := range sortedKeys(byUe) {
		ueRows := byUe[ue]
		sort.Slice(ueRows, func(i, j int) bool { return ueRows[i].plmn < ueRows[j].plmn })
		switch _, lerr := p.Lookup(ctx, ue); {
		case lerr == nil:
			rep.InTA += len(ueRows)
			continue
		case !errors.Is(lerr, provision.ErrNotFound):
			return rep, lerr // the TA is not usable: stop
		}
		marked, merr := anyMigrated(src, ueRows)
		if merr != nil {
			return rep, fmt.Errorf("read MongoDB: %w", merr)
		}
		if marked {
			rep.Skipped += len(ueRows)
			continue
		}
		created := false
		for _, r := range ueRows {
			if dryRun {
				rep.Copied++
				continue
			}
			if cerr := migrateRow(ctx, src, r, !created); cerr != nil {
				rep.Failed++
				logger.ProcLog.Errorf("[TA migration] a row of PLMN %s failed: %v", r.plmn, cerr)
				continue
			}
			created = true
			rep.Copied++
		}
	}
	if rep.Failed > 0 {
		return rep, fmt.Errorf("%d rows failed (see the log)", rep.Failed)
	}
	return rep, nil
}

func anyMigrated(src legacySource, rows []legacyRow) (bool, error) {
	for _, r := range rows {
		done, err := src.migrated(r.ueId, r.plmn)
		if err != nil || done {
			return done, err
		}
	}
	return false, nil
}

func migrateRow(ctx context.Context, src legacySource, r legacyRow, first bool) error {
	data, err := src.subscriber(r.ueId, r.plmn)
	if err != nil {
		return fmt.Errorf("read MongoDB: %w", err)
	}
	if err = TaSaveSubscriber(ctx, r.ueId, r.plmn, data, first, r.tenantId); err != nil {
		return err
	}
	return src.markMigrated(r.ueId, r.plmn)
}

// mongoLegacy reads the old subscriber rows from MongoDB.
type mongoLegacy struct{}

func (mongoLegacy) rows() ([]legacyRow, error) {
	docs, err := mongoapi.RestfulAPIGetMany(amDataColl, bson.M{})
	if err != nil {
		return nil, err
	}
	out := make([]legacyRow, 0, len(docs))
	for _, d := range docs {
		ue, _ := d["ueId"].(string)
		plmn, _ := d["servingPlmnId"].(string)
		tenant, _ := d["tenantId"].(string)
		if ue == "" || plmn == "" {
			continue // not a subscriber row
		}
		out = append(out, legacyRow{ueId: ue, plmn: plmn, tenantId: tenant})
	}
	return out, nil
}

func (mongoLegacy) subscriber(ueId, plmn string) (*SubsData, error) { return mongoSubsData(ueId, plmn) }

func (mongoLegacy) migrated(ueId, plmn string) (bool, error) {
	d, err := mongoapi.RestfulAPIGetOne(taMigrationColl, bson.M{"ueId": ueId, "servingPlmnId": plmn})
	return len(d) > 0, err
}

func (mongoLegacy) markMigrated(ueId, plmn string) error {
	_, err := mongoapi.RestfulAPIPutOne(taMigrationColl, bson.M{"ueId": ueId, "servingPlmnId": plmn},
		bson.M{"ueId": ueId, "servingPlmnId": plmn, "migratedAt": time.Now().UTC().Format(time.RFC3339)})
	return err
}
