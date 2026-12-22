// Package tasdkdb is UDR's database connector on top of tasdk
// (dbConnectorType: trust-anchor; "trust-anchor-sdk" is an alias).
//
// It implements database.DbConnector, so UDR's handlers (sbi/processor) stay exactly as
// upstream free5gc wrote them. The handlers speak MongoDB terms (collection name + bson
// filter); this package translates:
//
//	collection name ──schema.Lookup──► owner kind, category, key rule
//	filter["ueId"]  ──directory─────► the subscriber's TA owner
//	other filter values ────────────► the key (e.g. servingPlmnId → "amData_20893")
//
// Rules (see docs/ta-integration/PLAN.md phase 5):
//   - UDR never creates TA owners. Unknown subscriber → 404 USER_NOT_FOUND.
//   - A TA failure is a 500 SYSTEM_FAILURE, never a 404.
//   - PUT behaves like the MongoDB connector: top-level merge into an existing record.
//   - Read-modify-write (PATCH, PUT merge) holds a per-key lock in this process.
package tasdkdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	jsonpatch "github.com/evanphx/json-patch/v5"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/udr/internal/logger"
	"github.com/free5gc/udr/internal/util"
	"github.com/free5gc/util/mongoapi"
)

var (
	// ErrNotConnected: a request arrived before Connect succeeded.
	ErrNotConnected = errors.New("tasdkdb: trust anchor not connected yet")
	// ErrUserNotFound: the ueId has no phonebook entry.
	ErrUserNotFound = errors.New("tasdkdb: user not found")
	// ErrNotSupported: the operation is not UDR's job in this design.
	ErrNotSupported = errors.New("tasdkdb: not supported")
	// ErrBadPatch: the patch cannot be decoded or applied to the stored record
	// (Nudr: 403 MODIFY_NOT_ALLOWED, as upstream answered every PATCH failure).
	ErrBadPatch = errors.New("tasdkdb: patch cannot be applied")
)

// Config is what Connect needs. pkg/service fills it from udrcfg.yaml.
type Config struct {
	Addr              string
	Auth              taconn.Auth   // the core's identity at the TA (taconn.MTLSAuth)
	CallTimeout       time.Duration // 0 = tasdk default
	PhonebookCacheTTL time.Duration // 0 = tasdk default, < 0 = no cache
	RetryInterval     time.Duration // 0 = 2s
	// WatchLog, if not nil, gets the errors of the phonebook watch (directory.StartWatch).
	WatchLog func(err error)
}

// backend is everything a connected Connector uses. It is created once in Connect and
// never changed, so it needs no lock.
type backend struct {
	conn      *taconn.Conn // nil in tests
	store     *tastore.Store
	dir       *directory.Directory
	coreOwner uint64
	stopWatch func() // nil in tests
}

// Connector implements database.DbConnector. Create it with New, then call Connect.
//
// Why two steps: UDR builds its connector when the app is created (processor.go), but
// connects only in Start. Until Connect succeeds every call answers 500.
type Connector struct {
	b atomic.Pointer[backend] // nil until connected; atomic: read by many handler goroutines
}

// New returns an unconnected Connector.
func New() *Connector { return &Connector{} }

// Connect dials the TA (retrying until ctx ends) and makes the Connector usable.
func (c *Connector) Connect(ctx context.Context, cfg Config, onRetry func(attempt int, err error)) error {
	interval := cfg.RetryInterval
	if interval == 0 {
		interval = 2 * time.Second
	}
	conn, err := taconn.DialWithRetry(ctx, taconn.Config{
		Addr:        cfg.Addr,
		Auth:        cfg.Auth,
		CallTimeout: cfg.CallTimeout,
	}, interval, onRetry)
	if err != nil {
		return fmt.Errorf("tasdkdb connect: %w", err)
	}
	store := tastore.New(conn)
	dir := directory.New(store, conn.OwnerID(), directory.Options{CacheTTL: cfg.PhonebookCacheTTL})
	c.b.Store(&backend{
		conn:      conn,
		store:     store,
		dir:       dir,
		coreOwner: conn.OwnerID(),
		// The webconsole changes the phonebook in another process: follow its writes (D24).
		stopWatch: dir.StartWatch(conn, interval, cfg.WatchLog),
	})
	return nil
}

// Close releases the TA connection. Later calls answer 500.
func (c *Connector) Close() error {
	b := c.b.Swap(nil)
	if b == nil || b.conn == nil {
		return nil
	}
	b.stopWatch()
	return b.conn.Close()
}

// TaID returns the connected TA's ID, or "" (for logs).
func (c *Connector) TaID() string {
	if b := c.b.Load(); b != nil && b.conn != nil {
		return b.conn.TaID()
	}
	return ""
}

func (c *Connector) backend() (*backend, error) {
	b := c.b.Load()
	if b == nil {
		return nil, ErrNotConnected
	}
	return b, nil
}

// target is where one request goes.
type target struct {
	res    schema.Resource
	owner  uint64
	params schema.Params
	b      *backend
}

func (t target) key(name string) tastore.Key {
	return tastore.Key{Owner: t.owner, Category: t.res.Category, Name: name}
}

// resolve finds owner, category and parameters for a collection + filter.
func (c *Connector) resolve(ctx context.Context, coll string, filter bson.M) (target, error) {
	b, err := c.backend()
	if err != nil {
		return target{}, err
	}
	res, err := schema.Lookup(coll)
	if err != nil {
		return target{}, err
	}
	params := paramsFrom(filter)
	t := target{res: res, params: params, b: b}

	switch res.Owner {
	case schema.OwnerCore:
		t.owner = b.coreOwner
	case schema.OwnerSubscriber:
		ueID := ueIDFrom(filter)
		if ueID == "" {
			return target{}, fmt.Errorf("%w: %s needs a ueId in the filter", schema.ErrMissingParam, coll)
		}
		if coll == identityDataColl && isGPSI(ueID) {
			// Identity data may be asked for by GPSI (TS 29.505 IdentityData); the
			// phonebook is keyed by SUPI, so go through the GPSI index first.
			supi, err := b.dir.LookupGPSI(ctx, ueID)
			if errors.Is(err, directory.ErrNotFound) {
				return target{}, fmt.Errorf("%w: no GPSI index entry", ErrUserNotFound)
			}
			if err != nil {
				return target{}, err
			}
			ueID = supi
		}
		e, err := b.dir.Lookup(ctx, ueID)
		if errors.Is(err, directory.ErrNotFound) {
			// Not wrapped: directory.ErrNotFound == tastore.ErrNotFound would read as DATA_NOT_FOUND.
			return target{}, fmt.Errorf("%w: no phonebook entry", ErrUserNotFound)
		}
		if err != nil {
			return target{}, err
		}
		t.owner = e.OwnerID
	default:
		return target{}, fmt.Errorf("tasdkdb: %s has owner kind %v", coll, res.Owner)
	}
	return t, nil
}

// Problem turns an error of this connector into the ProblemDetails a Nudr handler
// returns, for reads and writes.
func Problem(err error) *models.ProblemDetails {
	switch {
	case errors.Is(err, ErrUserNotFound):
		return util.ProblemDetailsNotFound("USER_NOT_FOUND")
	case errors.Is(err, tastore.ErrNotFound):
		return util.ProblemDetailsNotFound("DATA_NOT_FOUND")
	case errors.Is(err, ErrBadPatch):
		return util.ProblemDetailsModifyNotAllowed("")
	default:
		// TA down, access denied, unknown collection, bad data: our fault, not the client's.
		// The full text (owner IDs, keys, the core's DID) goes to our log only.
		logger.DataRepoLog.Errorf("[tasdkdb] %v", err)
		return util.ProblemDetailsSystemFailure("data repository error, see the UDR log")
	}
}

// ctx: each TA call has its own deadline (taconn CallTimeout), so a background context
// cannot hang. The DbConnector interface has no context parameter.
func opCtx() context.Context { return context.Background() }

// GetDataFromDB reads one record.
func (c *Connector) GetDataFromDB(coll string, filter bson.M) (map[string]interface{}, *models.ProblemDetails) {
	ctx := opCtx()
	t, err := c.resolve(ctx, coll, filter)
	if err != nil {
		return nil, Problem(err)
	}
	name, err := t.res.Key(t.params)
	if err != nil {
		return nil, Problem(err)
	}
	data, err := t.b.store.Get(ctx, t.key(name))
	if err != nil {
		return nil, Problem(err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, Problem(fmt.Errorf("tasdkdb: %s %s is not a JSON object: %w", coll, name, err))
	}
	return out, nil
}

// GetDataFromDBWithArg reads one record. strength (a MongoDB collation) changes nothing
// here: the record is found by its key, and the key is built from the filter's key
// parameters (ueId, servingPlmnId, ...), which have one canonical spelling.
func (c *Connector) GetDataFromDBWithArg(coll string, filter bson.M, _ int) (
	map[string]interface{}, *models.ProblemDetails,
) {
	return c.GetDataFromDB(coll, filter)
}

// PutDataToDB stores a record and reports whether one existed before (200/204 vs 201).
// Like the MongoDB connector ($set), the top-level fields of data are merged into an
// existing record; fields not in data are kept.
func (c *Connector) PutDataToDB(coll string, filter bson.M, data map[string]interface{}) (bool, error) {
	ctx := opCtx()
	t, err := c.resolve(ctx, coll, filter)
	if err != nil {
		return false, err
	}
	name, err := t.res.Key(t.params)
	if err != nil {
		return false, err
	}
	before, _, err := t.b.store.Update(ctx, t.key(name), t.res.Type, func(current []byte) ([]byte, error) {
		merged := map[string]interface{}{}
		if current != nil {
			if uerr := json.Unmarshal(current, &merged); uerr != nil {
				return nil, fmt.Errorf("existing %s is not a JSON object: %w", name, uerr)
			}
		}
		for k, v := range data {
			merged[k] = v
		}
		return json.Marshal(merged)
	})
	if err != nil {
		return false, err
	}
	return before != nil, nil
}

// PatchDataToDBAndNotify applies a JSON Patch (RFC 6902) to one record. As in the
// MongoDB connector, patching a record that does not exist is an error.
// The "notify" part is done by the callers (processor/callback.go).
func (c *Connector) PatchDataToDBAndNotify(coll string, _ string, patchItem []models.PatchItem, filter bson.M) (
	origValue, newValue map[string]interface{}, err error,
) {
	ctx := opCtx()
	t, err := c.resolve(ctx, coll, filter)
	if err != nil {
		return nil, nil, err
	}
	name, err := t.res.Key(t.params)
	if err != nil {
		return nil, nil, err
	}
	patchJSON, err := json.Marshal(patchItem)
	if err != nil {
		return nil, nil, fmt.Errorf("tasdkdb patch: %w", err)
	}
	patch, err := jsonpatch.DecodePatch(patchJSON)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrBadPatch, err)
	}

	before, after, err := t.b.store.Update(ctx, t.key(name), t.res.Type, func(current []byte) ([]byte, error) {
		if current == nil {
			return nil, fmt.Errorf("patch %s: %w", name, tastore.ErrNotFound)
		}
		out, aerr := patch.Apply(current)
		if aerr != nil {
			return nil, fmt.Errorf("%w: %w", ErrBadPatch, aerr)
		}
		return out, nil
	})
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(before, &origValue); err != nil {
		return nil, nil, fmt.Errorf("tasdkdb patch: %w", err)
	}
	if err := json.Unmarshal(after, &newValue); err != nil {
		return nil, nil, fmt.Errorf("tasdkdb patch: %w", err)
	}
	return origValue, newValue, nil
}

// DeleteDataFromDB deletes one record. The interface has no error result, so errors
// are logged. Handlers that must report a failure use DeleteOneFromDB.
func (c *Connector) DeleteDataFromDB(coll string, filter bson.M) {
	err := c.DeleteOneFromDB(coll, filter)
	switch {
	case errors.Is(err, ErrUserNotFound):
		logger.DataRepoLog.Warnf("[tasdkdb] %v", err)
	case err != nil:
		logger.DataRepoLog.Errorf("[tasdkdb] %v", err)
	}
}

// DeleteOneFromDB deletes one record. Like MongoDB, deleting a missing record is not
// an error (and writes nothing).
func (c *Connector) DeleteOneFromDB(coll string, filter bson.M) error {
	ctx := opCtx()
	t, err := c.resolve(ctx, coll, filter)
	if err != nil {
		return fmt.Errorf("tasdkdb delete %s: %w", coll, err)
	}
	name, err := t.res.Key(t.params)
	if err != nil {
		return fmt.Errorf("tasdkdb delete %s: %w", coll, err)
	}
	if _, err := t.b.store.Delete(ctx, t.key(name)); err != nil {
		return fmt.Errorf("tasdkdb delete %s %s: %w", coll, name, err)
	}
	return nil
}

// MergePatchDataToDB applies a JSON merge patch (RFC 7396) to one record: nested
// objects are merged, null removes a field. Like mongoapi.RestfulAPIMergePatch, a
// missing record is not an error and nothing is written. (MongoDB's version writes
// the result with $set, so a null there does not remove the field.)
func (c *Connector) MergePatchDataToDB(coll string, filter bson.M, patch map[string]interface{}) error {
	ctx := opCtx()
	t, err := c.resolve(ctx, coll, filter)
	if err != nil {
		return err
	}
	name, err := t.res.Key(t.params)
	if err != nil {
		return err
	}
	patchJSON, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("tasdkdb merge patch %s: %w", name, err)
	}
	_, _, err = t.b.store.Update(ctx, t.key(name), t.res.Type, func(current []byte) ([]byte, error) {
		if current == nil {
			return nil, nil
		}
		out, merr := jsonpatch.MergePatch(current, patchJSON)
		if merr != nil {
			return nil, fmt.Errorf("%w: %w", ErrBadPatch, merr)
		}
		return out, nil
	})
	return err
}

// JSONPatchExtendDataToDB applies a JSON Patch (RFC 6902) to the field dataName of one
// record (e.g. operatorSpecificDataContainerMap); the patch paths are relative to
// that field. A missing field counts as an empty object. The record must exist.
// (mongoapi.RestfulAPIJSONPatchExtend writes the patched field's contents to the top
// level of the record with $set; here the result goes back into dataName, where the
// GET handler reads it.)
func (c *Connector) JSONPatchExtendDataToDB(coll string, filter bson.M, patchJSON []byte, dataName string) error {
	ctx := opCtx()
	t, err := c.resolve(ctx, coll, filter)
	if err != nil {
		return err
	}
	name, err := t.res.Key(t.params)
	if err != nil {
		return err
	}
	patch, err := jsonpatch.DecodePatch(patchJSON)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBadPatch, name, err)
	}
	_, _, err = t.b.store.Update(ctx, t.key(name), t.res.Type, func(current []byte) ([]byte, error) {
		if current == nil {
			return nil, fmt.Errorf("patch %s: %w", name, tastore.ErrNotFound)
		}
		return patchField(current, dataName, patch)
	})
	return err
}

// patchField applies patch to the field dataName of the JSON object record and returns
// the whole record. A missing or null field counts as an empty object.
func patchField(record []byte, dataName string, patch jsonpatch.Patch) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(record, &doc); err != nil {
		return nil, fmt.Errorf("record is not a JSON object: %w", err)
	}
	field := doc[dataName]
	if len(field) == 0 || string(field) == "null" {
		field = json.RawMessage(`{}`)
	}
	patched, err := patch.Apply(field)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBadPatch, dataName, err)
	}
	doc[dataName] = patched
	return json.Marshal(doc)
}

// GetManyFromDB lists the records of a collection that match the filter, comparing
// strings exactly (MongoDB's default collation).
// Like MongoDB, an unknown subscriber gives an empty list, not an error.
func (c *Connector) GetManyFromDB(coll string, filter bson.M) ([]map[string]interface{}, error) {
	return c.getMany(coll, filter, false)
}

// GetManyFromDBWithArg is GetManyFromDB with a MongoDB collation strength. Supported:
// COLLATION_STRENGTH_DEFAULT (exact) and COLLATION_STRENGTH_IGNORE_CASE (the one UDR's
// handlers use). Any other strength is an error, never silently ignored.
func (c *Connector) GetManyFromDBWithArg(coll string, filter bson.M, strength int) (
	[]map[string]interface{}, error,
) {
	switch strength {
	case mongoapi.COLLATION_STRENGTH_DEFAULT:
		return c.getMany(coll, filter, false)
	case mongoapi.COLLATION_STRENGTH_IGNORE_CASE:
		return c.getMany(coll, filter, true)
	default:
		return nil, fmt.Errorf("%w: %s: collation strength %d", ErrNotSupported, coll, strength)
	}
}

func (c *Connector) getMany(coll string, filter bson.M, foldCase bool) ([]map[string]interface{}, error) {
	ctx := opCtx()
	out := []map[string]interface{}{} // empty, not nil: callers compare with []map{}
	t, err := c.resolve(ctx, coll, filter)
	if errors.Is(err, ErrUserNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	prefix, err := t.res.ListPrefix(t.params)
	if err != nil {
		return nil, err
	}
	records, err := t.b.store.List(ctx, t.owner, t.res.Category, prefix)
	if err != nil {
		return nil, err
	}

	// Fields already used to pick owner and keys; old records do not contain them.
	skip := map[string]bool{"ueId": true}
	if t.res.List != nil && t.res.List.Param != "" {
		skip[t.res.List.Param] = true
	}

	names := make([]string, 0, len(records))
	for name := range records {
		names = append(names, name)
	}
	sort.Strings(names) // stable order for clients and tests

	for _, name := range names {
		var rec map[string]interface{}
		if err := json.Unmarshal(records[name], &rec); err != nil {
			return nil, fmt.Errorf("tasdkdb: %s %s is not a JSON object: %w", coll, name, err)
		}
		ok, err := matches(rec, filter, skip, foldCase)
		if err != nil {
			return nil, fmt.Errorf("tasdkdb: %s: %w", coll, err)
		}
		if ok {
			out = append(out, rec)
		}
	}
	return out, nil
}

// DeleteOwnerFromDB is not UDR's job: subscribers are added and removed by the
// provisioning side (webconsole, tasdk/provision). No UDR handler calls it.
func (c *Connector) DeleteOwnerFromDB(_ string) error {
	return fmt.Errorf("%w: DeleteOwnerFromDB: remove subscribers via the webconsole", ErrNotSupported)
}

// paramsFrom keeps the simple top-level filter values as strings.
// Operator entries ("$or", {"$exists": ...}) are not key material and are skipped.
func paramsFrom(filter bson.M) schema.Params {
	p := schema.Params{}
	for k, v := range filter {
		if len(k) > 0 && k[0] == '$' {
			continue
		}
		switch v.(type) {
		case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			p[k] = fmt.Sprint(v)
		}
	}
	return p
}

const identityDataColl = "subscriptionData.identityData"

// isGPSI reports whether a ueId is a GPSI rather than a SUPI (TS 29.571 Gpsi:
// "msisdn-..." or "extid-...").
func isGPSI(ueID string) bool {
	return strings.HasPrefix(ueID, "msisdn-") || strings.HasPrefix(ueID, "extid-")
}

// ueIDFrom finds the subscriber: filter["ueId"], or inside "$or" (identity data:
// processor/query_identity_data_by_supi_or_gpsi_document.go:25-30).
func ueIDFrom(filter bson.M) string {
	if s, ok := filter["ueId"].(string); ok && s != "" {
		return s
	}
	if subs, err := toFilters(filter["$or"]); err == nil {
		for _, sub := range subs {
			if s, ok := sub["ueId"].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}
