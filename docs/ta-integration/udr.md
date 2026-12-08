# What changed in UDR

UDR has three database modes, chosen by `dbConnectorType` in `config/udrcfg.yaml`:

| Value | Code | Status |
|---|---|---|
| `mongodb` | `internal/database/mongodb` | upstream code; Mongo connect is commented out in this fork |
| `trust-anchor` | `internal/database/tasdkdb` + `tasdk` | **the active setting** |
| `trust-anchor-sdk` | same as `trust-anchor` | alias: the name used in phases 5-6 |

The first TA connector (`internal/database/tadb` + `internal/ta`) was removed in phase 7.
`factory.Configuration.UsesTrustAnchor()` is the one place that knows which values mean "TA".

## The new connector: `internal/database/tasdkdb`

UDR's handlers (`internal/sbi/processor/*.go`) are upstream code and were **not changed**.
They call the `DbConnector` interface (`internal/database/database.go`) with a MongoDB
collection name and a MongoDB filter. `tasdkdb.Connector` implements that interface:

| Method | What it does |
|---|---|
| `GetDataFromDB` | read one record (schema → phonebook → `tastore.Get`) |
| `PutDataToDB` | merge the given fields into the record, like MongoDB's `$set`; returns "existed before" |
| `PatchDataToDBAndNotify` | apply a JSON Patch (RFC 6902); the record must exist |
| `DeleteDataFromDB` | write a tombstone |
| `GetManyFromDB` | list by key prefix, then keep records that match the filter (`filter.go`) |
| `DeleteOwnerFromDB` | not supported: removing subscribers is the webconsole's job |

Rules:
- UDR **never creates** a TA owner. A request for an unknown subscriber gets 404 `USER_NOT_FOUND`.
- A TA failure is a 500, never a 404.
- `GetManyFromDB` for an unknown subscriber returns an empty list (as MongoDB did).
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
  addr: 127.0.0.1:9000      # required; no default (in a container localhost is wrong)
  ownerId: 1                # optional, default 1 (TA admin-owner-id)
  callTimeout: 2s           # optional, default 2s
  phonebookCacheTtl: 30s    # optional, default 30s; negative = no cache
```
A missing `addr` stops UDR at startup with a clear message. Tests: `pkg/factory/config_test.go`.

## Other changes

- `internal/ta-pb/` was **deleted** in phase 5 (the old `internal/ta` then used `tasdk/pb`
  until it was deleted too, in phase 7). Reason: Go's protobuf library panics at startup when two copies of the same `.proto` are in
  one program (`protoregistry` default `conflictPolicy = "panic"`).
- `go.mod`: requires tasdk with `replace => ../../tasdk`. Consequence: UDR builds only inside the
  free5gc checkout (the parent folder must contain `tasdk/`).

## Known limits (not fixed yet)

- Some upstream handlers log a failed PUT and still answer 204
  (e.g. `processor/amf3_gpp_access_registration_document.go`). Handler code was left unchanged.
- Identity lookup by GPSI does not work: the phonebook is keyed by SUPI only.
- The per-record lock works inside one UDR process only. The TA has no "write only if unchanged"
  call, so two UDR instances could still overwrite each other.
