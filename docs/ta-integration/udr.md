# What changed in UDR

UDR has three database modes, chosen by `dbConnectorType` in `config/udrcfg.yaml`:

| Value | Code | Status |
|---|---|---|
| `mongodb` | `internal/database/mongodb` | **refused at startup** (decisions D32): the Mongo connect is commented out; the connector code stays because upstream has it |
| `trust-anchor` | `internal/database/tasdkdb` + `tasdk` | **the active setting** |
| `trust-anchor-sdk` | same as `trust-anchor` | alias: the name used in phases 5-6 |

The first TA connector (`internal/database/tadb` + `internal/ta`) was removed in phase 7.
`factory.Configuration.UsesTrustAnchor()` is the one place that knows which values mean "TA".

## The new connector: `internal/database/tasdkdb`

UDR's handlers (`internal/sbi/processor/*.go`) are upstream code. Two changes: error answers (below), and each
`mongoapi.X(...)` call is `p.X(...)` on the `DbConnector` interface (`internal/database/database.go`),
with the same arguments (decisions D26). Check it with
`git diff -U0 v1.4.4 -- internal/sbi | grep '^[-+]'`. They pass a MongoDB collection name and a
MongoDB filter. Both `mongodb.MongoDbConnector` and `tasdkdb.Connector` implement the interface:

| Method | What it does |
|---|---|
| `GetDataFromDB` | read one record (schema → phonebook → `tastore.Get`) |
| `PutDataToDB` | replace the whole record (D46; MongoDB's `$set` merged); returns "existed before" |
| `PatchDataToDBAndNotify` | apply a JSON Patch (RFC 6902); the record must exist |
| `MergePatchDataToDB` | JSON merge patch (RFC 7396); missing record: no write, no error (like `mongoapi`) |
| `JSONPatchExtendDataToDB` | JSON Patch on one field of the record (`operatorSpecificDataContainerMap`) |
| `DeleteOneFromDB` | write an empty value (D42); a missing record is no error. `DeleteDataFromDB`, which hid errors, is gone (D46) |
| `GetManyFromDB` | list by key prefix, then keep records that match the filter (`filter.go`) |
| `GetManyFromDBWithArg` | same, with a collation: `IGNORE_CASE` compares strings without case |
| `DeleteOwnerFromDB` | not supported: removing subscribers is the webconsole's job |

Rules:
- UDR **never creates** a TA owner. A request for an unknown subscriber gets 404 `USER_NOT_FOUND`.
- A TA failure is a 500, never a 404. Neither the answer nor the log contains the SUPI.
- `GetManyFromDB` for an unknown subscriber returns an empty list (as MongoDB did).
- No TA write when the data does not change (`tastore`): the audit log keeps every write.
- `filter.go` understands only the filter shapes UDR uses (`=`, `a.b`, `$exists`, `$in`, `$and`, `$or`).
  Anything else is an error, so a new upstream filter cannot be silently ignored.

## Startup (`pkg/service/init.go`)

In TA mode, `Start()` first calls `connectTrustAnchorSDK()`:
1. Dial the TA (`taconn.DialWithRetry`), retrying every 2 s and logging each failed attempt.
2. Only when connected: register at NRF and start the HTTP server.
3. If UDR is stopped while waiting, or the TA rejects the identity, UDR exits.

Why this order: once UDR is registered at NRF, UDM sends it requests. Before the TA connection
exists, all of them would fail.

On shutdown, `terminateProcedure` closes the TA connection.

## Configuration (`pkg/factory/config.go`)

```yaml
dbConnectorType: trust-anchor
trustAnchor:
  addr: 127.0.0.1:9446      # required: the TA's mTLS listener; no default (in a container localhost is wrong)
  keyFile: .../keys/udr.pem # required: UDR's key (#udr in the core's DID)
  did: did:web:dids.core.tandem.lab   # required: the core's DID
  taDid: did:key:z6Mk...    # required: the TA's DID (its start-up log)
  callTimeout: 2s           # optional, default 2s
  phonebookCacheTtl: 30s    # optional, default 30s; negative = no cache
```
A missing `addr` stops UDR at startup with a clear message. So does a duration without a unit:
YAML reads `callTimeout: 2` as 2 ns, so positive values below 1 ms are refused. A missing or unreadable
key file, or a `taDid` that is not a `did:key`, also stops the start (`taconn.MTLSConfig.Auth`). Tests: `pkg/factory/config_test.go`.

## Other changes

- `internal/ta-pb/` was **deleted** in phase 5 (the old `internal/ta` then used `tasdk/pb`
  until it was deleted too, in phase 7). Reason: Go's protobuf library panics at startup when two copies of the same `.proto` are in
  one program (`protoregistry` default `conflictPolicy = "panic"`).
- `go.mod`: requires tasdk with `replace => ../../tasdk`. Consequence: UDR builds only inside the
  free5gc checkout (the parent folder must contain `tasdk/`).

## Answers to failed writes (decisions D40)

Reads get their ProblemDetails from `GetDataFromDB`. Writes return a plain `error`; the handlers turn it
into an answer with `database.ProblemFor(err)` (= `tasdkdb.Problem`):

| Error | Answer |
|---|---|
| unknown subscriber (`tasdkdb.ErrUserNotFound`) | 404 `USER_NOT_FOUND` |
| missing record (`tastore.ErrNotFound`) | 404 `DATA_NOT_FOUND` |
| patch cannot be decoded or applied (`tasdkdb.ErrBadPatch`) | 403 `MODIFY_NOT_ALLOWED` |
| anything else (TA down, access denied, ...) | 500 `SYSTEM_FAILURE`, generic Detail; the full error only in the UDR log (D45) |

Before (upstream code): 7 PUT handlers logged the error and answered 204/200; 6 PATCH handlers
answered 403 for every error (the SQN PATCH even with status 500 and a 403 body); 2 answered 500 also
for an unknown subscriber; PUT ue-policy-set answered 201 for an update and after a failed write; a
successful PATCH of policy sm-data answered 403 (missing `return`). Tests:
`internal/sbi/processor/write_errors_test.go`, `tasdkdb/connector_test.go` (`TestProblemForWriteErrors`).

Since D46 the same mapping (`respondDBError` in `processor.go`) also answers these, which hid a TA failure:
the lists of PFDs, BDT data, SMF registrations and influence data (were 200 with no data), usage-monitoring
and ue-policy-set GET (404), sm-data GET and influence/BDT/usage-monitoring writes (403), and every DELETE
(204). Test: `TestTAFailureIs500WithoutInternals`.

PATCH policy sm-data stores each limit of the body as its own usage-monitoring record
(`usageMon_<limitId>`); a new limit is added. Before D46 it always answered 500 (wrong key parameter).

Influence data for an S-NSSAI without SD: the query matches records without the field (`BuildSnssaiMatchList`,
D47). Before, it asked for an empty string and never matched.

## Known limits (not fixed yet)

- Identity data by GPSI (`/subscription-data/msisdn-.../identity-data`) goes through the GPSI index
  (decisions D34; `tasdkdb.resolve`). Other collections are found by SUPI only, as in MongoDB.
- The per-record lock works inside one UDR process only. The TA has no "write only if unchanged"
  call, so two UDR instances could still overwrite each other.
