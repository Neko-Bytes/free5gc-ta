# tasdk: implementation plan and progress

`tasdk` is one Go module that both UDR and the webconsole (and later other NFs) use to
talk to the trust anchor (TA). It replaces the two diverged copies in
`NFs/udr/internal/{ta,ta-pb,database/tadb}` and `webconsole/backend/{ta,ta-pb}`.

Branch: `feature/ta-sdk` in free5gc, `NFs/udr`, `NFs/pcf` and `webconsole` (made from `feature/ta-integration`).
Module path: `github.com/Neko-Bytes/free5gc-ta/tasdk` (UDR, PCF and the webconsole use it with a `replace` line).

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

Phases 1-8 are history: they describe the plaintext legacy setup, which phase 9
replaced (mTLS, home DIDs, legacy code removed). Read them for the why, not for the current code.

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
- [x] Run with the whole core and a UE registration: done in-process in phase 7; with a real UE in phase 8
- [x] ~~Handlers log a failed PUT and still answer 204~~ Fixed 2026-12-10: write errors map like reads
      (`database.ProblemFor`, decisions D40; udr.md "Answers to failed writes"). Lab: a deregistration PATCH
      for a deleted subscriber had answered 403; now 404 (unit tests; not reproduced in the lab, the AMF
      did not send it again)
- [x] ~~Known limit: identity lookup by GPSI does not work~~ Fixed in phase 10: GPSI index (decisions D34)
- [x] Known limit: delete + re-create of a SUPI within the UDR phonebook cache TTL (decisions D24; fixed in 9.6)

### Phase 6: webconsole on tasdk (`provision`)
- [x] `tasdk/provision` + schema items and webconsole collections (step 6a). Create: owner → data →
      phonebook last. Delete: data → phonebook last (changed, see decisions D15)
- [x] Webconsole on `provision` (step 6b): old `ta/`, `ta-pb/` deleted; TA before MongoDB;
      errors answer 409 / 400 / 503 / 500; background connect; one smData item per slice
- [x] Category move (TA guide step 4) via the schema table: nothing in category 0 any more
- [x] Run against the real TA (step 6c): webconsole POST/PUT/DELETE, UDR reads the result (LOG.md)
- [x] Map which Mongo collections are subscriber data before removing the dual write: done in phase 10
      (table there; decisions D36, D37)

### Phase 7: clean-up and core-level checks
- [x] Delete old `ta/`, `ta-pb/`, `tadb/` in UDR and webconsole (webconsole: phase 6; UDR: phase 7)
- [x] `dbConnectorType: trust-anchor` now selects the tasdk connector; `trust-anchor-sdk` stays as an
      alias (decisions D21). Smoke test with the unchanged `config/udrcfg.yaml` against the real TA
- [x] Integration tests seed subscribers through the webconsole's code path (`WebUI.TaSaveSubscriber`
      → `provision`), from `InsertUeToMongoDB` / `DelUeFromMongoDB` (`test/trustanchor.go`, unit test
      `TestUeTaData`); UDR in the tests uses `trust-anchor`. `test/` is otherwise upstream v4.2.3 (decisions D22)
- [x] Submodule pointers = release v4.2.3 again; UDR fork merged with upstream v1.4.4, webconsole fork
      with v1.4.5 (decisions D23). Fixed the test build (`openapi`) and the NF config validation errors
- ~~Rebuild `bin/` (`make all`)~~ Not needed for any gate any more: phase 8 builds images from source.
      Only `run.sh` and `test.sh` use `bin/`; rebuild it before you use them.
- [x] UDR handlers back to upstream semantics (collation, merge patch, patch-extend, delete errors;
      decisions D25, D26); `tastore` skips unchanged writes (D27)
- [x] Core against the real TA, in-process (`./test.sh TestRegistration`, third run, LOG.md 2026-12-10):
      every UDR call of registration and session set-up goes through the TA (auth GET/PATCH, auth-status,
      am-data, amf-3gpp, smf-selection, smf-registrations, sdm-subscriptions, policy am-data, sm-data)
- ~~`./test.sh TestRegistration` passes end to end~~ No longer a gate (decisions D29). Its PDU session and
      ping need the test's own UPF namespace and the host's gtp5g; they failed on host state (stale
      `upfgtp` link), not on the TA. The UE end-to-end proof moves to phase 8. `test.sh` stays usable
      (it seeds into the TA, `TestUeTaData` keeps that code green); it is not maintained as a gate.
- ~~Tests that do not call `InsertUeToMongoDB` (`non3gpp_test.go`, `tngf_test.go`)~~ Dropped with D29.
- Known, not changed: `config/amfcfg.yaml:8` and `config/upfcfg.yaml:21` use `10.0.1.1` (commit `4559255`,
      2026-07-10; upstream v4.2.3 has `127.0.0.18`). No host interface has that address, so `run.sh` with
      these configs is not expected to work. Phase 8 uses its own configs.

- [x] Code review fixes (tasdk, UDR, webconsole; LOG.md 2026-12-10, decisions D30-D33)

### Phase 10: subscriber data out of MongoDB (decisions D34-D37)
Done before phase 8, so that the container lab tests the final data path. Numbered 10 because phases
8 and 9 were already named in D29.

What used MongoDB, and where it is now (verified in the code, LOG.md 2026-12-10):

| Data | Reader | Before | Now |
|---|---|---|---|
| authentication, amData, smData, smfSel, AM/SM policy | UDR (→ UDM, AUSF, PCF) | TA (phase 5) + webconsole MongoDB copy | TA only |
| flow rules, QoS flows, provisioned charging data | PCF directly | MongoDB | TA (`tasdk/policydata`, D36) |
| per-session charging rows (`ratingGroup`, quota) | PCF writes, CHF reads/updates | MongoDB | MongoDB (volatile, D36) |
| GPSI → SUPI map (`identityData`) | webconsole, UDR identity data | MongoDB | TA index + record (D34) |
| tenant of a subscriber | webconsole list | MongoDB `amData.tenantId` | TA record (D35) |
| users, tenants, profiles | webconsole | MongoDB | MongoDB (login without the TA; management data, D37) |

- [x] 10a. tasdk: GPSI index (`directory/gpsi.go`), `provision` keeps identity record and index in step
      (`Data.GPSI`), `provision.Patch` (merge under the per-SUPI lock), `policydata`, schema `webconsole.tenant`
- [x] 10b. UDR: identity data by GPSI through the index
- [x] 10c. Webconsole: TA only; MongoDB subscriber code commented out (`[MONGO REMOVED]`); tenant record;
      PATCH merges (RFC 7396) as MongoDB did; static IP check and charging list from the TA;
      unknown subscriber → 404
- [x] 10d. Webconsole: one-off migration `--migrate-mongo-to-ta [--dry-run]` with markers
- [x] 10e. PCF: `internal/tadata`, `trustAnchor` config (required), connect before NRF; five reads switched;
      submodule now on the fork (`submodule-pcf-ta-sdk`)
- [x] 10f. Test harness and configs: `config/pcfcfg.yaml`, `test/nfs_setup.go`, container lab (PCF image)
- [x] 10g. Migration against a real MongoDB + TA (container lab, LOG.md 2026-12-10): dry run, copy, second run
      copies nothing. Found and fixed: PCF's per-session charging copies were read as provisioned data;
      the UI's empty GPSI `"msisdn-"` was indexed as a real GPSI (second subscriber → "duplicate gpsi")
- [x] 10h. End to end in the lab: a subscriber with no MongoDB data gets its PDU sessions; PCF's session rows
      carry method and quota from the TA

### Phase 8: container lab (decisions D29)
Goal: the core, the TA, a gNB and a UE as containers; one UE registers, gets a PDU session and pings
through the UPF, with UDR and the webconsole on the TA. This replaces `test.sh` as the end-to-end proof.

Layout (tested with `docker compose config`, LOG.md 2026-12-10):
```
~/dfki/free5gc-compose/        upstream, pinned, never edited (checkout 887b9a1 = the TANDEM lab pin,
                               images v4.2.3 = our submodules; its main uses v4.3.0)
~/dfki/free5gc/docker/         ours, in the fork
  compose.yaml                 include: ../../free5gc-compose/docker-compose.yaml + overrides
  Dockerfile.udr, Dockerfile.webui
  config/udrcfg.yaml, config/webuicfg.yaml
```
How the override works: `include` loads the base file, and its relative paths stay relative to its own
folder. A service with the same name merges: `image`, `command` are replaced, a volume with the same
container path replaces the base mount, a new service is added. Do not use `-f base -f ours` instead:
then all relative paths resolve from the base folder, and our config mount silently points to theirs.

- [x] 8a. Host and base stack, unchanged upstream: `free5gc-compose` at `887b9a1` (checked out
      2026-12-10), `docker compose up`,
      subscriber in the upstream webui, UERANSIM UE registers, `ping -I uesimtun0` works.
      Proves the host (Docker without sudo, `sctp`, `gtp5g` version for the v4.2.3 UPF) before our changes.
      Done 2026-12-10: UE registers, two PDU sessions, ping 0% loss; gtp5g 0.9.16 works (README says 0.9.5).
      `ueransim` pinned by digest in `docker/compose.yaml`. `tngf` exits at start (upstream, unused).
- [x] 8b. **Built 2026-12-10**; banners show our commits (`docker/Dockerfile`, targets `udr`, `pcf`, `webui`). Images from our fork: `docker/Dockerfile.udr`, `Dockerfile.webui` (multi-stage; build context =
      free5gc root, because of the `replace => ../../tasdk` lines; runtime layout as in free5gc-compose
      `nf_udr/Dockerfile`: binary in `/free5gc`, configs in `/free5gc/config`). Check: the UDR start
      banner shows our commit. Done as: upstream image v4.2.3 as base, our binary on top; webui also gets
      our frontend (yarn build), because the fork changed it (webconsole `c5abd69`). Build context = the
      NF folder plus a named context `tasdk` (not the whole free5gc tree).
- [x] 8c. `docker/compose.yaml` (merge checked with `docker compose config`, LOG.md 2026-12-10): include the base; override `free5gc-udr`, `free5gc-pcf` (phase 10) and the webui (image + config);
      `config/udrcfg.yaml` = the free5gc-compose file with `dbConnectorType: trust-anchor` and the
      `trustAnchor` section. Check with `docker compose config`: our images, our config mounts, the
      other NFs unchanged. MongoDB stays (since phase 10 only for PCF/CHF per-session charging rows and the webui's users).
- [x] 8d. TA reachability: UDR, PCF and webui join the TA's Docker network (`trust-anchor_monitoring`,
      from `trust-anchor/docker-compose.yml`, service `trust-anchor`, port 9000) as an external network;
      `trustAnchor.addr: trust-anchor:9000`. The legacy listener has no authentication: do not publish it
      beyond `127.0.0.1` on the host (its default `TA_LEGACY_BIND`). Check: UDR logs `[tasdk] connected`
      before its NRF registration.
- [x] 8e. End to end: provision the UE's subscriber through our webui (→ `provision` → TA only; PCF reads
      its lists from the TA, phase 10); UERANSIM UE registers, PDU session, `ping -I uesimtun0`. Evidence: UDR log with every
      Nudr call answered from the TA; LOG.md entry. Then delete the subscriber in the webui, wait 30 s
      (UDR phonebook cache, D24) and check that a new registration is rejected.
- [x] 8f. Docs (first version written; finish after 8e): `docs/ta-integration/container-lab.md` (start, stop, reset the TA data, known limits);
      link from `README.md` and `howto.md`.

Decided in this phase: reset between runs = a new SUPI per run, TA volumes never wiped (decisions D38).
Still open:
- Pinned container IPs (the TANDEM lab pins UDR .60, webui .61 on `privnet`): needed only if the TA gets
  an allow list. The legacy listener has none.
- RAN: UERANSIM first (already in free5gc-compose, separate gNB and UE containers). OAI gNB/nrUE in
  RF-simulator mode (the TANDEM lab's RAN software) later, as one more override.

### Phase 9: the TA's target setup, legacy removed (decisions D28, D41, D42)
Target = what the TA repo defines for a core: profile `trust-anchor/config/TANDEM-core`, lab
`trust-anchor/deploy/tandem-lab-operator/`, flows of `trust-anchor/docs/free5gc-ta-tandem-integration.md`
(steps 1-4) and `docs/mtls-clients.md`. One core DID `did:web:dids.core.tandem.lab`, one key per NF
(`#udr`, `#pcf`, `#webconsole`), home DIDs from the TA's DID service. TANDEM's `taclient` is not used (D28).
- [x] 9a. `taconn.MTLSAuth` (Ed25519 key, DID in certificate, owner from `add_owner`; LOG.md 2026-12-20)
- [x] 9.1 Operator lab up (`setup.sh udr pcf webconsole`, ports 9446/8082); `#udr`, `#pcf`, `#webconsole`
      act as owner 1 (the core) under `did:web:dids.core.tandem.lab` (LOG.md 2026-12-20)
- [x] 9.2 `taconn.MTLSConfig` (`keyFile`, `did`, `taDid`) in UDR, PCF, webconsole; `ownerId` and the legacy
      defaults gone; `config/*.yaml` on the operator lab. `docker/config/` follows in 9.7
- [x] 9.3 `tasdk/didservice`: client of the DID service's internal API (create, remove key, delete)
- [x] 9.4 `provision.HomeDIDs` (create and delete in the TA doc's order); deletes write empty values (D42).
      Run against the operator lab: create, `#udr` reads through the admin link, enrollment key refused, delete
- [x] 9.5 UDR, PCF, webconsole on mTLS (webconsole also `didService`, `enrollmentKeyFile`); `config/*.yaml`.
      NF binaries against the operator lab: run in 9.7
- [x] 9.6 Phonebook cache invalidated by `subscribe_value_updates` (fixes D24); revoked key = stop, no retry (lab-tested with `#udr`, D44)
      (2026-12-20; lab: deleted UE rejected 1 s after the delete). Not done: a clearer hint for a key the TA
      refuses at the handshake (it looks like "TA unavailable", the TA does not say more)
- [x] 9.7 Container lab against the operator lab: provision, register, session, ping, delete (2026-12-20).
      Second PDU session not re-run (scratch body had the wrong DNN for slice 112233, not a TA problem)
- [x] 9.8 Remove legacy: `LegacyAuth` (now a test-only fake identity), `Conn.AddOwner`, legacy interop
      tests, legacy value readers (D5, bare-number phonebook), tombstone decoding; earlier the same day:
      `--migrate-mongo-to-ta`, `test/trustanchor.go` TA seeding (2026-12-20)
- [x] 9.9 UE takeover (TA doc step 3) as a lab tool `tasdk/cmd/ue-takeover`; core still registers the UE,
      two sessions, ping; delete works after it (2026-12-20). Found and fixed on the way: D43
- [x] D39 measurement: cross-owner writes cost the same as own writes (~0.2 ms, 2026-12-20). Open
      design question kept in D39: a separate category for context data

## Open decisions
1. ~~Relation to TANDEM's fork `sdr/free5gc-ta`~~ **Settled 2026-12-10 (decisions D28):** `tasdk` stays an
   independent implementation. History: D18 (2026-12-08, no access), LOG.md 2026-12-10. Facts: `notes/tandem.md`.
2. Final module path (matters only when the `replace` lines go away).
3. ~~Should volatile context (AMF/SMF registrations, SQN) live in TA?~~ **Settled 2026-12-10:** charging
   sessions stay in MongoDB (D36); UDR's volatile data stays in the TA, in the subscriber's owner (D39).

## To remember (not planned yet, needs research)
- Container lab: now phase 8. Still unplanned from that note: a provisioning CLI for seeding without the
  webui; key files mounted as files (needed with phase 9).

## Log
- 2026-12-08: phase 0 done; phase 1 code and tests written, not yet compiled.
- 2026-12-08: phases 1-3 green (`go vet`, `go test -race`). Phase 4 tests written and compile; not run (no TA running).
- 2026-12-08: phase 4 run against the real TA (Docker): 5/5 interop tests pass.
- 2026-12-08: phase 5 run against the real TA (UDR + NRF + curl): all checks as expected.
- 2026-12-08: phase 5 done in code: UDR `trust-anchor-sdk` connector, config, startup; UDR `go vet` + `go test -race ./...` green. Not yet run against a real TA.
