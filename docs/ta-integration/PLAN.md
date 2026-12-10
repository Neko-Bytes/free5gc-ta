# tasdk: implementation plan and progress

`tasdk` is one Go module that both UDR and the webconsole (and later other NFs) use to
talk to the trust anchor (TA). It replaces the two diverged copies in
`NFs/udr/internal/{ta,ta-pb,database/tadb}` and `webconsole/backend/{ta,ta-pb}`.

Branch: `feature/ta-sdk` in free5gc, `NFs/udr` and `webconsole` (made from `feature/ta-integration`).
Module path: `github.com/Neko-Bytes/free5gc-ta/tasdk` (UDR/webconsole will use it with a `replace` line).

## Why it is built like this

| Rule | Effect |
|---|---|
| Layers with one job each | A change from the TA team or from free5gc touches one package |
| Dependencies point one way: `provision → directory → tastore → taconn → pb`, `schema` stands alone | No package imports UDR or webconsole, so any NF can use tasdk |
| Interfaces at each seam, plus an in-memory fake | Everything above `taconn` is testable without a running TA |
| UDR keeps its `DbConnector` interface; tasdk sits behind it | UDR handlers stay as upstream wrote them, merges stay small |
| New config value `trust-anchor-sdk` next to the old `trust-anchor` | Old and new path run side by side until the new one is proven |
| New readers accept the old data format | UDR and webconsole can switch at different times |

Where a future change goes:

| Change | Package |
|---|---|
| TA changes `trust_anchor.proto` | `pb` (run `pb/gen.sh`), then interop tests |
| Legacy listener → mTLS / home DIDs | `taconn` (new `Auth` type) |
| New Nudr resource, key rename, category move | `schema` |
| Value format, tombstones, read-modify-write | `tastore` |
| Phonebook format, caching | `directory` |
| Order of writes when adding/deleting a subscriber | `provision` |

## Phases and steps

Legend: `[x]` done, `[ ]` open. Each phase ends with `gofmt -l .` empty,
`go vet ./...` and `go test -race ./...` green.

### Phase 0: branch and empty module
- [x] Branch `feature/ta-sdk` in the three checkouts
- [x] `go mod init github.com/Neko-Bytes/free5gc-ta/tasdk`
- [x] This plan

### Phase 1: generated stubs + connection layer (`pb`, `taconn`)
- [x] `pb/gen.sh`: regenerates the stubs, writes `pb/SOURCE` (TA commit + tool versions)
- [x] `pb/*.pb.go` generated from trust-anchor-client `55daa20`
- [x] `taconn/errors.go`: gRPC status → `ErrUnavailable`, `ErrDenied`, `ErrUnauthenticated`, ...
- [x] `taconn/auth.go`: `Auth` interface, `LegacyAuth` (id-bin, owner check at startup)
- [x] `taconn/conn.go`: `Dial`, `DialWithRetry`, `Read`, `Write`, `ListCategory`, `AddOwner`, per-call timeout
- [x] Tests with an in-memory fake TA (`conn_test.go`, `errors_test.go`)
- [x] `go mod tidy`, `go vet`, `go test -race` green (indirect deps = UDR's versions)

Go concepts in this phase: package vs module, `go.mod`, interfaces with unexported
methods, `context.WithTimeout` + `defer cancel()`, wrapping errors with `%w` and testing
them with `errors.Is`, table-driven tests, `bufconn` (in-memory gRPC server).

### Phase 2: storage contract (`tastore`)
- [x] `Store` (concrete type): `Get`, `Put` (returns `created`), `Delete` (returns `existed`), `List(prefix)`, `Update`
- [x] `Backend` interface below it: `*taconn.Conn` (real) and `*MemBackend` (fake) both satisfy it
- [x] Value envelope `{"tasdk":1,"t":type,"del":bool,"d":data}`; `ErrNotFound` for empty, `""`, `null` and tombstones
- [x] Reader accepts legacy raw values written by today's code
- [x] No separate grpcstore needed: `tastore.New(conn)`
- [x] `Update`: per-key lock in this process (SQN read-modify-write)
- [x] Tests: envelope/legacy decoding, tombstone round trip, 50 parallel `Update`s

### Phase 3: schema and phonebook (`schema`, `directory`)
- [x] Table collName → (owner kind, category, key rules, list prefix); unknown collName = error (30 collections)
- [x] Version 1 keeps the keys of provisioned data (written by webconsole); fixes keys that collided or never matched (marked "fixed" in `schema/table.go`)
- [x] Test scans UDR's source and fails if UDR uses a collection the table does not know
- [x] `directory`: `Lookup`, `Register` (fails if exists), `Remove`, `Forget`, `List`; value `{ownerId, homeDid}`, also reads a bare number; cache with TTL (default 30 s)

### Phase 4: interop tests against a real TA (`interop`, build tag `interop`)
- [x] Written: missing key = empty; write/read; tastore on real TA; admin link after `AddOwner`; no link = PERMISSION_DENIED
- [x] Run against a real TA (trust-anchor `d69ec0a`, Docker): 5/5 pass. Confirms: a read without
      access gives PERMISSION_DENIED (the comment at `trust_anchor.proto:316` is outdated)

### Phase 5: UDR adapter
- [x] UDR's old `internal/ta` now uses `tasdk/pb`; old `internal/ta-pb` deleted (two copies of the
      same proto in one binary panic at startup: protobuf `conflictPolicy = "panic"`)
- [x] `go.mod`: `require tasdk v0.0.0` + `replace => ../../tasdk`; `evanphx/json-patch/v5` direct
- [x] `NFs/udr/internal/database/tasdkdb`: implements `DbConnector` with tasdk
      (`connector.go`; `filter.go` = small Mongo-filter matcher for "get many")
- [x] Config: `dbConnectorType: trust-anchor-sdk`, `trustAnchor.ownerId`, `callTimeout`, `phonebookCacheTtl`;
      no `localhost` default (validation error instead); example lines in `config/udrcfg.yaml`
- [x] Startup: connect to the TA BEFORE NRF registration, retry until connected or stopped; close on shutdown
- [x] UDR never creates owners; unknown SUPI → 404 USER_NOT_FOUND; TA errors → 500, never 404
- [x] PUT = top-level merge like Mongo's `$set`; PATCH = RFC 6902 via json-patch/v5 like the Mongo path
- [x] Tests with MemBackend (`connector_test.go`, `filter_test.go`, `pkg/factory/config_test.go`); whole UDR suite green
- [x] Run UDR with `trust-anchor-sdk` against the real TA (UDR + NRF, Nudr calls with curl): 11 calls as expected.
      See LOG.md 2026-12-08 "Phase 5 against the real TA"
- [ ] Run with the whole core and a UE registration (moved to phase 7: needs subscribers provisioned by phase 6)
- [ ] Known, not changed (handler code untouched): some handlers log a failed PUT and still answer 204
      (e.g. `processor/amf3_gpp_access_registration_document.go:50-54`). Fix later in the handlers if needed.
      Seen on the real TA: PUT authentication-status for an unknown SUPI → 204 (`processor/authentication_status_document.go:27-31`).
- [ ] Known limit: identity lookup by GPSI does not work (the phonebook is keyed by SUPI)
- [ ] Known limit: delete + re-create of a SUPI within the UDR phonebook cache TTL (decisions D24)

### Phase 6: webconsole on tasdk (`provision`)
- [x] `tasdk/provision` + schema items and webconsole collections (step 6a). Create: owner → data →
      phonebook last. Delete: data → phonebook last (changed, see decisions D15)
- [x] Webconsole on `provision` (step 6b): old `ta/`, `ta-pb/` deleted; TA before MongoDB;
      errors answer 409 / 400 / 503 / 500; background connect; one smData item per slice
- [x] Category move (TA guide step 4) via the schema table: nothing in category 0 any more
- [x] Run against the real TA (step 6c): webconsole POST/PUT/DELETE, UDR reads the result (LOG.md)
- [ ] Map which Mongo collections are subscriber data before removing the dual write
      (known so far: PCF and CHF read flow rules, QoS flows, charging data from MongoDB directly)

### Phase 7: clean-up and end-to-end
- [x] Delete old `ta/`, `ta-pb/`, `tadb/` in UDR and webconsole (webconsole: phase 6; UDR: phase 7)
- [x] `dbConnectorType: trust-anchor` now selects the tasdk connector; `trust-anchor-sdk` stays as an
      alias (decisions D21). Smoke test with the unchanged `config/udrcfg.yaml` against the real TA
- [x] Integration tests seed subscribers through the webconsole's code path (`WebUI.TaSaveSubscriber`
      → `provision`), from `InsertUeToMongoDB` / `DelUeFromMongoDB` (`test/trustanchor.go`, unit test
      `TestUeTaData`); UDR in the tests uses `trust-anchor`. `test/` is otherwise upstream v4.2.3 (decisions D22)
- [x] Submodule pointers = release v4.2.3 again; UDR fork merged with upstream v1.4.4, webconsole fork
      with v1.4.5 (decisions D23). Fixed the test build (`openapi`) and the NF config validation errors
- [ ] Rebuild `bin/` (`make all`): the binaries are from the old NF versions
- [x] UDR handlers back to upstream semantics (collation, merge patch, patch-extend, delete errors;
      decisions D25, D26); `tastore` skips unchanged writes (D27)
- [ ] Tests that do not call `InsertUeToMongoDB` (`non3gpp_test.go`, `tngf_test.go`): not checked
- [ ] `./test.sh TestRegistration` passes with UDR on TA (needs the Docker TA and MongoDB:
      PCF and CHF read flow rules, QoS flows and charging data from MongoDB directly)

### Phase 8: TANDEM target (after talking to TANDEM about `sdr/free5gc-ta`)
- [ ] `taconn.MTLSAuth` (Ed25519 key, DID in certificate, owner from `add_owner`)
- [ ] Home DIDs in `provision`; cache invalidation via `subscribe_value_updates`; UE takeover test

## Open decisions
1. Relation to TANDEM's fork `sdr/free5gc-ta` (`git-in.dfki.de/sdr/free5gc-ta`, branch `feature/ta-integration`).
   **New fact (TA main `903a8f5`, merged 2026-12-08):** the TA guide's section "State" says TANDEM already built
   steps 1-4 there and merged them on 2026-11-20: a shared mTLS client `taclient` used by UDR and webconsole,
   home DIDs, the UE takeover test, and the category move. That overlaps with our phases 1, 6 and 8.
   Decide before phase 6: build on their `taclient`, merge with it, or keep `tasdk` separate.
   **2026-12-08:** no read access to the fork (GitLab: not found / no permission). User decision: continue
   with `tasdk` (decisions D18). Revisit when access is granted.
2. Final module path (matters only when the `replace` lines go away).
3. Should volatile context (AMF/SMF registrations, SQN) live in TA? A schema-table choice; settle before phase 8.

## To remember (not planned yet, needs research)
- **Container lab: free5gc core, gNB and UE as separate containers, attached to the TA's Docker network.**
  Likely start: upstream `free5gc-compose` (with UERANSIM), swap in our UDR and webconsole images.
  Open research: matching image versions to our v1.4.x submodules, gtp5g on the host for UPF,
  UERANSIM vs free-ran-ue, reaching the TA via an external network (`trust-anchor_monitoring` /
  `tandem-lab-operator_core`, unverified).
  Things already kept in mind in the phases so this stays easy later: no `localhost` defaults,
  connect to the TA before registering at NRF, Docker build context = free5gc root (because of
  the `replace` lines), a provisioning CLI for seeding, key files mounted as files (phase 8).

## Log
- 2026-12-08: phase 0 done; phase 1 code and tests written, not yet compiled.
- 2026-12-08: phases 1-3 green (`go vet`, `go test -race`). Phase 4 tests written and compile; not run (no TA running).
- 2026-12-08: phase 4 run against the real TA (Docker): 5/5 interop tests pass.
- 2026-12-08: phase 5 run against the real TA (UDR + NRF + curl): all checks as expected.
- 2026-12-08: phase 5 done in code: UDR `trust-anchor-sdk` connector, config, startup; UDR `go vet` + `go test -race ./...` green. Not yet run against a real TA.
