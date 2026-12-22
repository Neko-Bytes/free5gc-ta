# Work log

Newest entry at the bottom. Each entry: what was done, how it was checked, what went wrong.
"Tests" = `go vet` and `go test -race` unless said otherwise.

---

## 2026-12-08 — Phase 0: branch and empty module

- Created branch `feature/ta-sdk` from `feature/ta-integration` in `free5gc`, `NFs/udr`, `webconsole`.
  All three were clean and in sync with their remotes before.
- `go mod init github.com/Neko-Bytes/free5gc-ta/tasdk` in `free5gc/tasdk/`.

## 2026-12-08 — Phase 1: stubs and `taconn`

- Wrote `pb/gen.sh` and generated the stubs from trust-anchor-client `55daa20`
  (protoc 3.21.12, protoc-gen-go v1.36.11, protoc-gen-go-grpc 1.6.2: same as the old stubs).
- The proto has no `option go_package`, so `gen.sh` passes the Go path with `-M`.
- Wrote `taconn`: errors, `LegacyAuth`, `Conn`, `Dial`, `DialWithRetry`.
- Pinned gRPC v1.82.0 and protobuf v1.36.11, the versions UDR uses, so tasdk does not upgrade UDR.
- Tests: 15 tests with a fake TA in memory. All pass.
- Found: the proto says `read` returns empty when "the caller has no access"; the TA handler
  docs say `PERMISSION_DENIED`. Left for the interop test `TestNoLinkIsDenied`.

## 2026-12-08 — Phase 2: `tastore`

- `Store` on top of a small `Backend` interface (real: `taconn.Conn`, fake: `MemBackend`).
- Envelope format, legacy reading, tombstones, `Update` with a per-key lock.
- Tests: envelope table (11 cases), 50 parallel updates lose nothing. All pass.

## 2026-12-08 — Phase 3: `schema` and `directory`

- Collected UDR's collection names: 30 stored collections (29 literals in `internal/sbi` + `applicationData.pfds`).
  `applicationData.influenceData.subsToNotify` is kept in memory, not stored.
- Table v1: keys written by the webconsole unchanged; broken keys fixed (see `schema/table.go` comments).
- `directory`: phonebook with 30 s cache, reads the old bare-number format.
- Tests: table checks, UDR-source scan (`TestCoversAllUDRCollections`), cache expiry with a fake clock. All pass.

## 2026-12-08 — Phase 4: interop tests (written, not run)

- 5 tests behind build tag `interop`. They compile.
- Not run: no TA was running (nothing on ports 9000/9443).

## 2026-12-08 — Phase 5: UDR connector

- New `NFs/udr/internal/database/tasdkdb` (`connector.go`, `filter.go`), new mode `trust-anchor-sdk`.
- Config fields `ownerId`, `callTimeout`, `phonebookCacheTtl`; `addr` required in the new mode.
- Startup: TA connection before NRF registration; connection closed on shutdown.
- Problem found: Go's protobuf library panics when two copies of the same proto are linked
  (`protoregistry` `conflictPolicy = "panic"`). Fix: old `internal/ta` now uses `tasdk/pb`;
  `internal/ta-pb` deleted.
- Problem found: import cycle in a test (test imported `database`, which imports `tasdkdb`).
  Fix: the interface check moved to `database.go`.
- Checked that `yaml.v2` reads `"2s"` as a `time.Duration` (`pkg/factory/config_test.go`).
- Tests: UDR `go vet ./...` clean; `go test -race ./...` all pass (including the existing
  `internal/sbi` API tests). New UDR tests: 24 top-level tests.

## 2026-12-08 — Clean-up and docs

- Removed `MemBackend.Raw` (unused).
- Moved `PLAN.md` from `tasdk/` to `docs/ta-integration/` and wrote these docs.
- tasdk: 44 top-level unit tests, all pass.
- Tried to start the TA with Docker: `permission denied ... /var/run/docker.sock`
  (user not in the `docker` group). Waiting for the user to start it.

## 2026-12-08 — Commits and push

- One commit per phase, in the order the work was done. Each commit holds the final state of its
  files (e.g. `tastore` is committed without the later-removed `MemBackend.Raw`).
- Each tasdk phase commit was built and tested on its own in a temporary worktree.
- Remote branches (existing branches were not touched):

  | Checkout | Local branch | Remote branch |
  |---|---|---|
  | `free5gc` | `feature/ta-sdk` | `feature/ta-sdk` |
  | `NFs/udr` | `feature/ta-sdk` | `submodule-udr-ta-sdk` (`.gitmodules` now tracks it) |
  | `webconsole` | `feature/ta-sdk` | not pushed yet (no changes before phase 6) |

- Order for submodules: commit and push the submodule first, then commit the new pointer in `free5gc`.
- From now on: commit and push when a phase is finished.

## 2026-12-08 — trust-anchor: merged `origin/main` into `5g-integration`

- `origin/main` had one new commit: `903a8f5` "docs: free5gc-ta integration guide describes what was built".
  It changes only `docs/free5gc-ta-tandem-integration.md` and `deploy/tandem-lab-operator/README.md`.
- Merged with `git merge --no-ff origin/main` → merge commit `55fc9ba`. No conflicts
  (`5g-integration` had not changed those two files). Not pushed.
- **Important for our plan:** the guide's new section "State" says TANDEM's fork `sdr/free5gc-ta`
  (branch `feature/ta-integration`) already has steps 1-4, merged 2026-11-20: `taclient` (shared mTLS
  client, stubs in `taclient/tapb/` from the same client commit `55daa20` as ours), home DIDs, UE takeover,
  category move. See PLAN.md, open decision 1.

## 2026-12-08 — trust-anchor: `trust-anchor-web` did not build (Docker)

- Symptom: `docker compose up --build` failed at the `trust-anchor-web` service.
- Cause: TA commit `14f0b78` moved the gRPC proto into the `trust-anchor-client` crate.
  `src/bin/web_console.rs` still generated it itself (`include_proto!`), and missed two new
  proto fields (`GetCategory.ta_id`, `CatConfig.write_decision_function`).
- Fix: commit `d69ec0a` on `5g-integration` (use `trust_anchor::protos`, set the two fields).
  Checked with `cargo check --bin trust-anchor-web`. Not pushed.
- Lesson: when the TA proto changes, every client must follow: our Go stubs too (`tasdk/pb/gen.sh`).

## 2026-12-08 — Phase 4: interop tests run against the real TA

- TA: full Docker stack from trust-anchor `5g-integration` `d69ec0a` (legacy listener `127.0.0.1:9000`).
- `go test -tags=interop -count=1 -v ./interop/`: **5/5 pass**.
- The TA was fresh: the test's `AddOwner` returned owner 2. The admin link to it was usable after 1 ms.
- `TestNoLinkIsDenied` passed: reading another owner's category without a link gives
  `PERMISSION_DENIED` (→ `taconn.ErrDenied`). The proto comment that says "empty value" is outdated.
- Left in the TA (cannot be deleted): owner 2, values in category `0x7f` of owners 1 and 2.

## 2026-12-08 — Phase 5 against the real TA (UDR + NRF, calls with curl)

**Setup** (all temporary, in the Claude scratchpad; the repo's `bin/` and `config/` were not changed):
- UDR built from `feature/ta-sdk` with `go build ./cmd`. Config = `config/udrcfg.yaml` with
  `dbConnectorType: trust-anchor-sdk`.
- NRF = existing `bin/nrf` with a config copy that sets `oauth: false`, so curl needs no token.
- Test subscriber `imsi-208930000000001` written with a small tasdk program (what phase 6 will do):
  `AddOwner` → owner 4; `auth` and `amData_20893` in category 3; phonebook entry written **last**.

**Startup log**: `[tasdk] connecting` → `[tasdk] connected` → `register to NRF successfully` →
`Server started`. The order of decision D11 works.

**Calls** (base `http://127.0.0.4:8000/nudr-dr/v2/subscription-data`):

| # | Call | Result | As expected? |
|---|---|---|---|
| 1 | GET `/{ue}/authentication-data/authentication-subscription` | 200, record | yes |
| 2 | GET `/{ue}/20893/provisioned-data/am-data` | 200, record | yes |
| 3 | GET auth-subscription, unknown SUPI | 404 `USER_NOT_FOUND` | yes |
| 4 | GET am-data, PLMN 20894 (no record) | 404 `DATA_NOT_FOUND` | yes |
| 5 | PATCH auth-subscription, replace `/sequenceNumber` (what UDM does) | 204; GET shows the new SQN | yes |
| 6 | PUT authentication-status, then GET | 204, then 200 with the record | yes |
| 7 | PUT authentication-status, unknown SUPI | **204**; UDR log: `tasdkdb: user not found` | connector yes; handler ignores the error (upstream code, known item) |
| 8 | PUT amf-3gpp-access, then GET | 204, then 200 | yes |
| 9 | GET sm-data, no records | 200 `{"sharedSmSubsDataIds":null}` | yes: same as with MongoDB (empty list) |

- Log warning `unexpected end of JSON input` during call 9: upstream handler `HandleQuerySmData`
  parses the optional `single-nssai` query even when it is missing. Harmless.
- Shutdown (Ctrl-C): SBI stopped, deregistered from NRF, UDR terminated.
- Not tested here: a TA outage while UDR runs (covered by unit tests), a full core with UE registration
  (phase 7).

## 2026-12-08 — Tried to read TANDEM's fork `sdr/free5gc-ta`

- `git clone git@git-in.dfki.de:sdr/free5gc-ta.git` → GitLab: "could not be found or you don't have
  permission to view it". HTTPS asks for a login. Our SSH key works (`intralogistik-demo/trust-anchor` lists fine).
- So: no access with this account. Everything we know about the fork comes from the TA docs
  (`trust-anchor/docs/free5gc-ta-tandem-integration.md`). Open decision 1 in PLAN.md stays open.

## 2026-12-08 — Phase 6a: `schema` items and `provision`

- Decision: continue with `tasdk` without TANDEM's fork (no access). See decisions D18.
- `schema`: `ItemKey`, `InList`, `SubscriberCategories`; 4 webconsole-only collections
  (`webAuth` cat 3; `flowRules_`, `qosFlows_`, `chargingDatas_` cat 4).
- New package `provision`: Create / Put / Delete / Lookup / List / Get / Items.
- Changed the plan: delete order is now data first, phonebook last (decisions D15).
- Tests: 13 new `provision` tests + 3 schema tests. tasdk and UDR: vet clean, `-race` all pass
  (UDR uses the changed schema).

## 2026-12-08 — Phase 6b: webconsole on `provision`

- New: `WebUI/ta_subscriber.go` (rewritten), `webui_service/trust_anchor.go`, `ta_subscriber_test.go`.
- Deleted: `backend/ta/`, `backend/ta-pb/` (old client and stubs; would clash with `tasdk/pb`).
- Handlers call the TA before MongoDB and answer TA errors (409/400/503/500). Before, errors were
  only logged. DELETE of several subscribers now also deletes them in the TA (before: MongoDB only).
- Fixed on the way: all slices are stored (M1); SM policy DNN keys are unescaped for the UI (M4);
  nothing is written to category 0 any more (M3); no panic if `permanentKey` is missing.
- tasdk: `schema.ParamOf/ParamPrefix` and `provision.Subscriber.Each` (subscriber list: amData of
  every PLMN).
- `go.mod`: tasdk with `replace => ../tasdk`. `go.sum` unchanged (same gRPC/protobuf versions).
- Tests: webconsole `go vet` clean, `go test -race ./backend/...` pass (4 new tests).

## 2026-12-08 — Phase 6c: webconsole + UDR against the real TA

**Setup** (scratchpad): NRF (`oauth: false`), UDR (`trust-anchor-sdk`, `phonebookCacheTtl: 1s`),
webconsole with an unchanged copy of `config/webuicfg.yaml`. Login `admin`/`free5gc`.

| # | Call | Result |
|---|---|---|
| W1 | webconsole POST `imsi-208930000000010` (2 slices, flow rule, QoS flow) | 201; log `[TA] created subscriber ... as owner 5` |
| W2 | same POST again | 409 (from the MongoDB check that runs first) |
| W3 | webconsole GET list | both TA subscribers, with PLMN and GPSI |
| U1-U5 | UDR GET auth / am-data / sm-data / sm-data with `single-nssai` / smf-selection | 200; **both slices**; the filter returns only `112233` |
| W4 | webconsole GET subscriber | from the TA: 2 slices, flow rule, QoS flow, OPc, DNN keys |
| W5 | webconsole PUT with 1 slice | 204; UDR sm-data now has 1 slice |
| W6 | webconsole DELETE | 204; UDR (after 1 s cache) → 404 `USER_NOT_FOUND` |
| W8 | DELETE again | 204 (`was in TA: false`) |

- First try with `imsi-...0002` got 409 from the **MongoDB** check: MongoDB still held old test
  subscribers `...0002` and `...0003`. Not a TA problem.
- A scratch config with `billingServer.enable: false` is refused by upstream validation
  (`required` on a bool). Used the unchanged config instead.
- Found: `.gitmodules` pointed `webconsole` to upstream free5gc, but its commits exist only in the fork.
  Fixed together with the phase 6 pointer (branch `submodule-webconsole-ta-sdk`).
- Left in the TA: owner 5 (tombstoned data). Left in MongoDB: nothing new.

## 2026-12-08 — Phase 7, steps 1-2: old UDR TA code removed, `trust-anchor` = tasdk

- Deleted `NFs/udr/internal/ta/` and `NFs/udr/internal/database/tadb/` (the first TA connector).
- `init.go`: old `TaInit` (start) and `TaClose` (stop) removed; unused `time` import removed.
- `dbConnectorType: trust-anchor` now selects `tasdkdb`; `trust-anchor-sdk` is an alias
  (`factory.Configuration.UsesTrustAnchor()`, decisions D21). `config/udrcfg.yaml` keeps
  `trust-anchor`; only its comments changed.
- `go mod tidy`: `google.golang.org/grpc` moved to indirect (UDR no longer imports it itself).
- Tests: UDR vet clean, `-race` all pass (`TestConnectorTypes` replaces `TestOldConnectorTypesStillValid`).
- Smoke test with the unchanged `config/udrcfg.yaml` + Docker TA: `[tasdk] connected` → NRF →
  `Server started`; `imsi-208930000000001` → 200, unknown SUPI → 404 `USER_NOT_FOUND`.
- From now on: Claude only commits; the user pushes.

## 2026-12-10 — Phase 7, step 3: integration tests seed the TA (written, blocked)

- `test/go.mod`: `require tasdk v0.0.0` + `replace => ../tasdk`. The replace lines of UDR and the
  webconsole do not count, because Go reads only the main module's `replace`. MVS raised gRPC to
  v1.82.0, protobuf to v1.36.11 and some `golang.org/x/*` and otel versions (what tasdk/UDR already use).
- `test/nfs_setup.go`: the test UDR uses `dbConnectorType: trust-anchor`, `127.0.0.1:9000`, owner 1,
  phonebook cache off (the tests delete and re-create the same SUPI as a new owner).
- New `test/trustanchor.go`: `InsertUeToTA` / `DelUeFromTA` with `provision.Put` / `Delete`.
  It writes the exact test structs (auth, amData, smfSel, smData per slice, am/sm policy). It does
  not use the webconsole's `taData`: that rebuilds the auth data from the web form and loses
  `EAP_AKA_PRIME` (`TestEAPAKAPrimeAuthentication`).
- `InsertUeToMongoDB` / `DelUeFromMongoDB` call them first. Names and the 40+ call sites stay as upstream.
  MongoDB writes stay: PCF reads QoS flows, flow rules and charging data from MongoDB directly
  (`NFs/pcf/internal/sbi/processor/smpolicy.go:177,192,207`), and so does CHF (`pkg/abmf/abmf.go:134`).
- Test: `TestUeTaData` (in-memory TA): all records found, 3 smData items, EAP-AKA' kept, delete +
  re-seed gives a new owner. Run: `go test -run TestUeTaData . -args noinit` (without `noinit`,
  `init()` in `ngsetup_test.go:34` starts all NFs).
- **Blocker found (not caused by this change):** the `test` module does not compile at `HEAD`.
  `test/go.mod` pins `openapi v1.2.5-0.20260527003827-02dc71b4d94f` (upstream commit `07a18e0`),
  where `RegistrationContextContainer.AnN2ApId` is `*int32`. AMF v1.4.4 uses `openapi v1.2.4`
  (`int32`) → `NFs/amf/internal/gmm/handler.go:1221` fails. With `openapi v1.2.4` in a scratch
  go.mod (`-modfile`), `go build`, `go vet` and `TestUeTaData` pass. Vet shows only 3 old warnings
  (`ngsetup_test.go:139`, `nrdc_test.go:900,911`; `test.sh` uses `-vet=off`).
- Not done: `go mod tidy` (needs network for test-only deps of deps); run against the real TA.

## 2026-12-10 — Phase 7, step 3: `openapi` fixed in the test module

- User decision: no NF code changes just to make the tests pass. None are needed:
  only `test/go.mod` changes. `openapi v1.2.4` (the version all v1.4.x NFs use) replaces upstream's
  pseudo-version, marked `[TA FORK]` in a comment.
- go.sum hash of `openapi v1.2.4` checked against `NFs/amf/go.sum` (same). The old pseudo-version lines
  stay in go.sum until `go mod tidy` can run with network.
- In the repo now: `go build ./...` OK, `go vet ./...` only the 3 old warnings, `TestUeTaData -race` pass.
- Step 4 (`./test.sh TestRegistration`) not run: needs the Docker TA (port 9000 not listening) and sudo.

## 2026-12-10 — Phase 7, step 4: first `./test.sh TestRegistration` run; root cause fixed

- Log (user's run, scratchpad): the test binary panicked in `init()` before any NF started. UDR never
  reached `[tasdk] connecting`; its config validated. AMF, SMF, PCF and NEF configs failed validation
  (`namf-callback`, `nsmf-callback`, `npcf-callback`, `nnef-callback`); NEF then panicked on its nil
  config (`NFs/nef/pkg/factory/config.go:394`). UPF: `open Gtp5g: ... operation not supported`.
- **Root cause:** fork commit `f3aae58` (2026-07-10, "Commiting upstream/main changes") took the
  v4.2.3 files but recorded 11 submodule pointers of the previous release (AMF v1.4.4 instead of v1.4.5,
  and ausf, chf, n3iwf, nef, nrf, pcf, smf, udm, upf, webconsole). Typical when the submodule checkouts
  are not updated before committing a merge. `test/`, `config/` = v4.2.3; NFs = older → the `openapi`
  mismatch (step 3) and the callback names both came from this.
- First attempt (not kept): `openapi v1.2.4` pin and callback names removed in `test/` with `[TA FORK]`
  comments. Reverted: they hid the cause and made `test/` differ from upstream.
- Fix:
  - 10 unmodified NFs checked out at their v4.2.3 pointers (all clean, objects present locally).
  - `NFs/udr`: merged upstream `v1.4.4` (5 commits: concurrent-map-write crash fix, OAuth token on SDM
    callbacks). No conflicts. UDR gofmt, vet, `go test -race ./...` green. Commit `1a698a7`.
  - `webconsole`: merged upstream `v1.4.5` (27 commits, mostly frontend and deps). Conflict in `go.mod`
    resolved to the higher version of each line (mongo-driver v1.17.7, x/crypto v0.50.0); `go mod tidy`
    offline. Backend vet, `go test -race` green. Commit `c19e51f`. Frontend not built.
  - `test/go.mod`: upstream's `openapi` line back. In v4.2.3 only AMF uses that version; upstream UDR
    v1.4.4 uses v1.2.4 like ours.
- Check: a temporary test that calls all 11 `*Config()` builders of `test/nfs_setup.go`: all valid with
  upstream's unchanged config. Test module builds; vet only the 3 old warnings.
- Test seed now uses the webconsole's own code path (decisions D22). My earlier reason for not doing so
  was wrong: `WebAuthSubToModels` keeps `AuthenticationMethod` (`webconsole/backend/WebUI/utils.go:30`);
  the hardcoded 5G-AKA is in the test's Mongo helper (`test/mongodb.go:44`). `TestUeTaData` now
  compares the stored auth record field by field. Green with `-race`.
- Environment, for the user: gtp5g 0.9.16 is built for kernels 6.8.0-117 and -124 only; running kernel
  is 6.8.0-155. Rebuild from `~/gtp5g`.

## 2026-12-10 — Phase 7, step 4: second run; UDR handler parity, no-op writes

- Second `TestRegistration` run (user's log): `[tasdk] connected` → NRF → registration, 5G-AKA, SQN
  PATCH, AMF registration all OK through the TA. PDU session failed: UDR answered sm-data for
  `{"sst":1,"sd":"fedcba"}` with an empty list; the subscriber has `FEDCBA`.
- Cause: upstream queries with `COLLATION_STRENGTH_IGNORE_CASE`; the pre-tasdk Mongo removal dropped it
  in 4 handlers (and passed `0`, an invalid strength, in `default.go`). Fix: D25, UDR commit `94dc810`.
  `TestGetManySmDataIgnoreCase` replays the case; a mutation check (fix disabled) makes it fail.
- Review of the whole handler diff against upstream v1.4.4 found more behaviour changes from that
  rewrite (D26): UePolicySet and SmData PATCH were `$set` instead of merge patch; operator-specific
  data PATCH patched the whole record instead of `operatorSpecificDataContainerMap` (paths wrong, GET
  never sees the change); influence-data DELETE swallowed TA errors (204 instead of 500); 7 empty
  `else {}` blocks. Fix: `DbConnector.MergePatchDataToDB`, `JSONPatchExtendDataToDB`, `DeleteOneFromDB`
  (Mongo: the `mongoapi` call; TA: tested in `connector_test.go`); handlers = upstream text with
  `p.X`. The remaining diff is only `mongoapi.X` → `p.X` (plus `GetOne` → `GetDataFromDB`).
- Found on the way: `tastore.Put` and `Update` wrote even when the data did not change (rule: no
  write without a change). Fix: D27. New tests in `tastore/store_test.go`.
- Checks: tasdk, UDR, webconsole backend: gofmt, vet, `go test -race ./...` green. Test module builds;
  `TestUeTaData` green. Interop tests compile (`-tags=interop`), not run (they write into the TA).
- Docs: `udr.md` (handler rule, methods, known upstream bugs), `tasdk.md` (tastore rules), D9 corrected.

## 2026-12-10 — Phase 7, step 4: third run; lint

- Third `TestRegistration` run: UDR now answers sm-data for `sd:"fedcba"` with 200 (the D25 fix works;
  SMF no longer logs "SessionManagementSubscriptionData from UDM is nil"). All UDR calls of the
  registration went through the TA (auth GET/PATCH, auth-status, am-data, amf-3gpp, smf-selection,
  smf-registrations, sdm-subscriptions, policy am-data, sm-data).
- New blocker, not TA: `bin/upf` stopped at start with `open Gtp5g: open link: create: file exists`
  (a `upfgtp` link left in `UPFns` by an earlier run). Without UPF, SMF has no PFCP association and skips
  the UPF (`NFs/smf/internal/context/user_plane_information.go:946`), so it reports "UE IP pool
  exhausted" and the PDU session fails.
- golangci-lint (new rule): tasdk 0 issues; UDR tasdkdb+service 11 → 7 (removed the `err` shadows in
  this phase's code; the rest predates it: gci import order, 3 long test lines, one shadow in `PutDataToDB`).

## 2026-12-10 — TANDEM repos cloned; relation to `sdr/free5gc-ta` checked

- Access granted. Cloned `git-in.dfki.de:sdr/free5gc-ta` (`650a06b`) and `sdr/tandem` (`88dc9ce`) next to
  `free5gc/`. Read only; nothing built or run.
- Compared `taclient` + their UDR/webconsole branches with `tasdk`. Result in `notes/tandem.md`; summary in
  PLAN.md open decision 1. Phase 8 set on hold.
- Found: their UDR (`origin/submodule-udr-v1.4.4`) queries sm-data without the ignore-case collation that
  upstream v1.4.4 uses, and its TA filter compares with `reflect.DeepEqual`. That is the bug of our D25.
  Not reported to TANDEM (needs the user's OK).
- Docs/setup: workspace `CLAUDE.md` (layout, rules, test seeding line), `.claude/rules/tandem.md`.
- Same day, user decision: `sdr/free5gc-ta` is TANDEM's implementation; `tasdk` stays separate (decisions
  D28). PLAN.md open decision 1 settled; phase 8 renamed "mTLS and home DIDs" and no longer on hold.

## 2026-12-10 — Phase 7 closed; phase 8 = container lab

- User decision: no gNB/UE in hand-made network namespaces; gNB and UE as containers (D29).
- Checked `free5gc-compose` at the TANDEM lab pin `887b9a1` (scratch clone): no free5gc source and no
  submodules; it runs prebuilt upstream images (`free5gc/<nf>:v4.2.3`) with its own configs on `privnet`
  10.100.200.0/24, and ships UERANSIM (`free5gc/ueransim`, gNB + UE). The user's clone
  (`~/dfki/free5gc-compose`, `3d203f7`) defaults to v4.3.0: check out `887b9a1`.
- Tested the override with `docker compose config` (no containers started): our file `include`s the base
  file and overrides `free5gc-udr`. Result: our image and our config mount for UDR; NRF keeps its own
  config path. With `-f base -f ours` instead, our relative config path resolved into the base folder.
- TA side: `trust-anchor/docker-compose.yml` has network `monitoring` (→ `trust-anchor_monitoring`),
  service `trust-anchor`, legacy port published only on `127.0.0.1` by default.
- PLAN.md: phase 7 closed (TestRegistration as gate dropped, D29); phase 8 container lab (8a-8f);
  mTLS renumbered to phase 9 (forward references in decisions.md and tasdk.md updated; older LOG
  entries keep "phase 8" as written).

## 2026-12-10 — Phase 8: lab files written (8b, 8c)

- `~/dfki/free5gc-compose` checked out at `887b9a1` (images v4.2.3).
- `docker/compose.yaml`: `include` of free5gc-compose + overrides for `free5gc-udr`, `free5gc-webui`
  (our image, `build`, our config, extra network `trust-anchor_monitoring`); project name `tasdk-lab`.
  `docker compose config`: our two images and config mounts; UDR keeps its `udr.free5gc.org` alias on
  `privnet`; the other services keep upstream images v4.2.3 and their own config paths.
- `docker/Dockerfile`: upstream `free5gc/udr|webui:v4.2.3` as base, only our binary (and the webui's
  frontend) on top. Same idea as TANDEM's `free5gc-ta/images/Dockerfile` (`650a06b`, read only, nothing
  copied); differences: our webui frontend is rebuilt (the fork changed it), and the build context is the
  NF folder plus a named context `tasdk` instead of a `git archive` of committed files.
- `docker/config/*.yaml`: free5gc-compose's files + `[TA LAB]` lines (`trustAnchor.addr: trust-anchor:9000`).
- Not built, not run: the Docker socket needs sudo for this user (8a blocked on the user).
- Docs: `container-lab.md`, linked from `README.md`.

## 2026-12-10 — Code review fixes (tasdk, UDR, webconsole)

Two `/code-review high` runs (other sessions): tasdk + UDR, then the webconsole TA code. Each finding
re-checked in the code (TA side in `trust-anchor/src/api/rpc.rs` and `src/state/mod.rs`).
- tasdk:
  - `provision`: Create/Put/Delete per SUPI serialized (`internal/keylock`, moved out of tastore). Without
    the lock, 20 parallel creates/puts added 5 owners (mutation check); with it, 1.
  - `provision`: invalid SUPI refused before `AddOwner` (an empty SUPI from an unmapped GPSI in PATCH
    added an owner, then `Register` refused it).
  - `directory.Remove`: delete, then forget; in-flight lookups no longer re-cache (`gen`). The race test
    fails without the guard.
  - `taconn`: a refused owner stops `DialWithRetry` (the real TA answers INTERNAL; the fake TA answered
    UNAUTHENTICATED and hid this).
  - SUPI no longer in error texts (`directory.redact`, provision messages).
- UDR: `mongodb` refused (D32); durations without a unit refused; no SUPI in the 404/500 error chain.
  golangci-lint tasdkdb + pkg: 10 → 0.
- Webconsole: tenant leak in the list fixed (D30); MongoDB-only rows listed again; GPSI map written after
  the TA step (POST, PUT); PATCH: TA first and only the records the MongoDB PATCH changes; multi-delete
  per subscriber in both stores; `mongodb` section required again (a config without it crashed);
  shutdown closes the TA after the HTTP server; error answers and logs without SUPI or internal text.
  golangci-lint WebUI + factory + webui_service: 22 → 0.
- Not changed (decided or upstream): GPSI identity lookup (known limit), D24 cache, batch POST stops
  half-way (upstream), per-PLMN delete (D31), UDR exit code 0 after a refused TA identity (upstream
  `Start()` pattern).
- Checks: gofmt, go vet (tasdk also `-tags=interop`), `go test -race ./...` and golangci-lint 0 issues in
  tasdk, UDR (tasdkdb, pkg) and webconsole (WebUI, factory, webui_service); `test/` `TestUeTaData` green.
  Not run: the container lab, TestRegistration, interop tests against a real TA.

## 2026-12-10 — Phase 10: subscriber data out of MongoDB

Research first (all in the code): every MongoDB use of PCF, CHF and the webconsole.
- PCF reads flow rules, QoS flows and charging data from MongoDB directly (`smpolicy.go`, `notifier.go`),
  and **writes** a per-session copy of the charging document (`getOrigData` strips `_id`, the copy gets
  `ratingGroup`, so `RestfulAPIPutOne` inserts; util v1.3.2 `mongoapi.go`). PCF deletes the copies at
  session end. CHF reads and updates only these copies, on every credit request (`abmf.go:132`, `rating.go:160`).
- TA: no delete RPC (`trust_anchor.proto`), each write chained to the previous one (`src/state/mod.rs`).
  So per-session rows stay in MongoDB (D36); users, tenants and profiles too (D37).
- Webconsole: subscriber MongoDB reads also in the static IP check (`api_verify.go`) and the charging
  pages (`api_charging.go`); PATCH merged in MongoDB (`RestfulAPIMergePatch`), but the TA path replaced
  whole records: fixed with `provision.Patch`.

Done (PLAN 10a-10f): GPSI index (D34), tenant record (D35), PCF on the TA (D36), webconsole TA-only with
the MongoDB code commented out, migration command (D37), configs, harness, lab. PCF is now a fork
submodule (`.gitmodules`: fork URL, branch `submodule-pcf-ta-sdk`; remote `upstream` added locally).

Checks:
- tasdk: gofmt, `go vet ./...` and `-tags=interop`, `go test -race ./...` (6 packages ok), golangci-lint 0.
  Mutation check: without the GPSI release in `Delete`, `TestGPSIFollowsCreatePutDelete` fails.
- UDR: vet, `go test -race ./...` ok, golangci-lint (tasdkdb, pkg) 0.
- Webconsole: vet, `go test -race ./...` ok, golangci-lint (WebUI, factory, webui_service) 0;
  `go run . --help` shows the new flags.
- PCF: vet, `go test -race ./...` ok, golangci-lint (tadata, processor, pkg) 0. `go mod tidy` raised
  indirect versions (grpc v1.82.0, x/net, otel), as in UDR.
- `test/`: `go vet` (only the 3 known upstream findings), `TestUeTaData` ok.
- `docker compose config` shows our PCF image and config.
- Not run: the migration against real MongoDB + TA, TestRegistration, the container lab, interop tests.

## 2026-12-10 — Phase 8: container lab run end to end (also PLAN 10g, 10h)

Host: Docker without sudo (user in group `docker`), `sctp` and gtp5g 0.9.16 loaded.

1. 8a, upstream stack unchanged (free5gc-compose 887b9a1): subscriber posted through the upstream webui API
   (body generated with the frontend's own `SubscriptionMapperImpl` and `defaultSubscriptionDTO`), UE
   registered, two PDU sessions, `ping -I uesimtun0 8.8.8.8` 0% loss. gtp5g 0.9.16 works (README: 0.9.5).
   `tngf` exits at start (`cannot find interface name`), unused. UERANSIM digest pinned in our compose.
   Upstream MongoDB after the run: `policyData.ues.chargingData` 8 rows = 4 provisioned + 4 PCF session
   copies with `ratingGroup` (D36 seen at runtime). Dumped with `mongodump` for the migration test.
2. 8b/8d: our images built; banners show UDR `038475c5`, PCF `be9d0aab`, webui `5574a097`; all three log
   the TA connection before NRF.
3. 10g, migration: upstream subscriber collections restored into the lab MongoDB. Dry run: the SUPI was in
   the TA already (earlier phases) → skipped, correct. Renamed to a fresh SUPI: dry run 1, run 1 copied 1,
   run 2 copied 0 (in the TA), 1 marker. Read back through our webui: 4 charging rows, 2 flow rules,
   2 QoS flows, 2 slices.
   **Bug found and fixed (webconsole):** the migration read PCF's session copies as provisioned charging
   data (filter `{ueId, servingPlmnId}` matched all 8 rows). Now `ratingGroup` must not exist
   (`mongo_legacy.go`); checked on the lab data: 4 rows.
   **Bug found and fixed (webconsole):** an empty GPSI field arrives as `gpsis: ["msisdn-"]`; `taData` indexed
   `"msisdn-"` as a GPSI, so a second subscriber without GPSI got 400 "duplicate gpsi". Now `"msisdn-"` means
   no GPSI, as upstream `validate()` treated it. Test `TestTaEmptyGPSIIsNone` (fails without the fix).
4. 8e/10h: UE with the migrated SUPI: registration, two PDU sessions, ping 0% loss. Subscriber created through
   our webui (201, **0 documents in MongoDB**): registration, sessions, ping 0% loss; PCF wrote 4 session rows
   (`ratingGroup` 5-8) with method/quota from the TA (Offline 0 on 01010203; Online 100000 / 5000 on 01112233).
   UDR 19 requests, PCF 3, no ERROR/WARN lines.
5. DELETE in our webui → 204, GET → 404; after 32 s a new registration is rejected: UDR 404 "User not found"
   → UDM 404 → AUSF 404 → AMF Registration Reject. Cause `CONGESTION`: the AMF uses it for every AUSF error
   (`NFs/amf/internal/gmm/handler.go:1711-1712`), not ours.

Checks after the fixes: webconsole gofmt, `go vet ./...`, `go test -race ./...` ok, golangci-lint (WebUI,
webui_service, factory) 0. Decision D38 (new SUPI per run). Not run: TestRegistration (`test.sh`), interop.

## 2026-12-10 — D39 settled; UDR write errors (phase 5 leftover)

- D39: UDR's volatile data stays in the TA, in the subscriber owner. Research: TA keeps current value +
  SHA-256 per version only (`trust_anchor.proto` History); cross-owner writes go through a per-category
  check (`src/state/mod.rs` `write`); lab: 3 TA writes per registration; unchanged values are already
  skipped (`tastore.Put`). D37's reasons corrected (the TA does not keep old values).
- Lab finding: `PATCH amf-3gpp-access` for a deleted subscriber answered 403 (any error → 403). Survey of
  all 22 write sites in `internal/sbi/processor`: 7 answered success after a failed write, 6 answered
  403 for any error, 2 answered 500 for an unknown subscriber, 1 fell through to 201; plus policy sm-data
  PATCH answered 403 on success. Fixed 17 sites with `database.ProblemFor` (D40); `tasdkdb.ErrBadPatch`.
- Tests: `write_errors_test.go` (17 handlers × 3 errors, 201/204, sm-data success); mutation check: with
  the old handler code the tests fail exactly at the fixed sites. `TestProblemForWriteErrors`,
  `TestJSONPatchExtendBadPatchWritesNothing`, invalid-path test now requires ErrBadPatch.
- Checks: UDR gofmt, `go vet ./...`, `go test -race ./...` ok; golangci-lint processor/database/pkg:
  4 findings, all present before the change (committed code linted in a scratch copy): 3 gci caused by the
  `[MONGO REMOVED]` comments in import blocks, 1 whitespace in an untouched file.
- Lab with the new UDR (SUPI ...1803): registration, sessions, ping ok; delete → re-registration rejected
  (UDR 404). The deregistration PATCH did not recur in this run: that path is covered by unit tests only.

## 2026-12-20 — Phase 9a: `taconn.MTLSAuth` (code and in-memory tests)

- Contract read: `trust-anchor/docs/mtls-clients.md`. TA side checked: `add_owner` over mTLS returns
  the owner bound to the caller's DID, or binds a new one (`src/api/rpc.rs` `add_owner`); the TA parses
  the client certificate like `trust-anchor-client/src/identity.rs` `parse_peer_certificate` (exactly one
  `did:` SAN URI, Ed25519 key). So over mTLS `provision.Create` cannot make subscriber owners: phase 9b.
- New: `taconn/mtls.go` (`MTLSAuth{Key, DID, TADID}`, `LoadKeyFile`), `taconn/didkey.go` (`DIDKey`,
  base58btc). No new dependency (standard library only). `TADID` from config, checked in
  `tls.Config.VerifyConnection` (runs also with `InsecureSkipVerify` and on resumption).
- `DIDKey` cross-checked once in the scratchpad against an independent encoder: the TA's OpenSSL test
  certificate gives the DID that the TA's Rust test asserts. The committed test pins the RFC 8032
  test-1 key instead (no TA content in tasdk).
- Tests: `mtls_test.go` (real TLS 1.3 over bufconn, fake TA that binds DIDs to owners: same owner per
  key, configured DID presented, no `id-bin`, wrong TA rejected, add_owner errors and their retry
  class, validate, `LoadKeyFile`), `didkey_test.go`. Mutation check: with `verifyTACert` returning nil,
  `TestMTLSRejectsWrongTA` and `TestVerifyTACertNeedsOneDID` fail.
- Checks: tasdk gofmt, `go vet ./...`, `go test -race ./...` (175 tests) ok; golangci-lint v2.11.4 0
  (also `interop` with `--build-tags=interop`).
- Interop against the lab TA (`config/TA`, mTLS on 127.0.0.1:9443, `TA_DID` from `docker logs
  trust-anchor`): `go test -tags=interop -run MTLS ./interop/` 2/2 pass. A fresh key became owner 10 at TA
  `TrustAnchor`; a second connection got the same owner and read the value the first one wrote into its
  category 0x7f; a wrong TA DID failed the handshake with the "expected <DID>" error.
- No NF uses `MTLSAuth` yet (config wiring is the next step).

## 2026-12-20 — Phase 9 replanned (D41, D42); 9.1 operator lab; 9.2 mTLS config in the NFs

- Plan: the TA repo is the specification (D41); deletes write empty values (D42). PLAN.md phase 9 rewritten.
- 9.1: `trust-anchor/deploy/tandem-lab-operator`: `./setup.sh udr pcf webconsole`, then
  `TA_PORT=9446 DID_SERVICE_PORT=8082 docker compose up --build -d` (defaults taken by the old lab).
  TA log: `Admin owner 1 bound to did:web:dids.core.tandem.lab`, TA DID `did:key:z6Mkuwco...yeedZ`.
  A scratch client with `MTLSAuth{DID: did:web:dids.core.tandem.lab}`: `#udr`, `#pcf`, `#webconsole` each got
  owner 1 at TA `TANDEM-Operator`; the core enrollment key (not in the core's document) was refused (TA log:
  "certificate key is not an authentication key"; client: Unavailable, "server preface: EOF").
- 9.2: `taconn.MTLSConfig` + `Auth()`; UDR, PCF and webconsole embed it in `trustAnchor` (yaml inline) and
  check it in their config validation; `tasdkdb.Config` and `tadata.Config` take a `taconn.Auth`; `ownerId`,
  the webconsole's `127.0.0.1:9000` default and owner 1 removed; webconsole `trustAnchor` now required.
  `config/udrcfg.yaml`, `pcfcfg.yaml`, `webuicfg.yaml` point at the operator lab. `test/nfs_setup.go`: the
  two `OwnerID` lines removed so the module compiles (`test.sh` is not maintained, D41).
- Checks: tasdk, UDR, PCF, webconsole: gofmt, `go vet ./...`, `go test -race ./...` ok; golangci-lint 0 on
  the rule's packages. `test/`: `go vet` ok. Not run: the NFs against the operator lab (needs 9.4 for
  subscribers); `docker/config/` still has the old legacy settings (9.7).

## 2026-12-20 — Phase 9.3-9.5: home DIDs (`didservice`, `provision.HomeDIDs`), webconsole on them

- `tasdk/didservice`: Create, RemoveKey, Delete of the DID service's internal API (`trust-anchor/docs/did-service.md`);
  timeouts, 64 KiB answer limit, the home DID's ID checked before it goes into a path.
- `provision`: `Owners{NewOwner, Retire}` replaces `OwnerAdder`. `HomeDIDs` follows the TA doc's step 2 and the TA
  team's `deploy/tandem-lab-operator/e2e.sh`: create → `add_owner` as the home DID with the core enrollment key
  (retried 15 s) → remove the enrollment key; on a later failure the home DID is deleted again. Delete: data → retire
  (delete the home DID) → phonebook. The phonebook entry carries `homeDid`. `tastore.Delete` writes an empty value (D42).
- Webconsole: `trustAnchor.didService` and `enrollmentKeyFile` required; `provision.New(HomeDIDs, ...)`. Removed:
  `--migrate-mongo-to-ta` (`ta_migrate.go`, `mongo_legacy.go`, flags, `RunMigration`). `test/`: TA seeding removed
  (`trustanchor.go`, `trustanchor_test.go`; `test.sh` is not maintained, D41).
- Run against the operator lab (scratch program, `provision` as the webconsole uses it, as `#webconsole`): create
  `imsi-001011797795474` → owner 3, home DID `...:ue:ba8f...`, 16 ms; `#udr` read the amData through the admin link;
  2 s later the enrollment key as the home DID was refused (TA: "certificate key is not an authentication key");
  delete → DID service "deleted", TA refresh "gone", phonebook not found, stored value `""`. Right after the key
  removal (ms) the TA still accepted the enrollment key: its documented ~1 s (TA doc "Timing").
  An earlier run (owner 2, `...:ue:65a2...`) used a wrong key name in the scratch program; it was deleted the same way.
- Checks: tasdk, webconsole: gofmt, `go vet ./...`, `go test -race ./...` ok; golangci-lint 0 (tasdk all,
  webconsole WebUI/factory/webui_service). `test/`: vet ok, compiles (`go test -exec /bin/true`).
  Pre-commit hook: `test/` is compiled, not run (its TestMain starts the core).
- Not run: UDR, PCF and webconsole binaries against the operator lab; `docker/config/` still legacy (9.7).

## 2026-12-20 — Phase 9.7: container lab against the TA's operator lab

- `docker/compose.yaml`: external network `tandem-lab-operator_core` (was `trust-anchor_monitoring`); the operator
  lab's `generated/keys/*.pem` mounted read-only, each NF only its own key (webui also `core-enrollment.pem`).
  `docker/config/{udr,pcf,webui}cfg.yaml`: `trust-anchor:9443`, `keyFile`, `did`, `taDid`; webui `did-service:8080`.
  `container-lab.md` rewritten for the operator lab.
- Run (`docker compose up -d`, images rebuilt from the working tree):
  - UDR, PCF, webui: `connected to trust anchor TANDEM-Operator` as `did:web:dids.core.tandem.lab` (webui: owner 1).
  - Create through the webui API (new SUPI, D38): 201 in 27 ms; DID service created a home DID, the TA bound it to
    owner 4, then the DID service removed `#core-enrollment`.
  - UE (UERANSIM): registration accepted, PDU session 1 up (`uesimtun0` 10.60.0.4), ping 8.8.8.8 through the UPF
    (2 of 3 answered; the first is lost as in earlier runs).
  - PDU session 2 refused by SMF (5GSM cause 50): the body for this run came from `test/` data helpers, which give
    slice 112233 the DNN `internet2`; the lab UE asks for `internet`. The webui's form defaults match the UE; not
    re-run.
  - Delete through the webui: 204; DID service deleted the home DID, TA refresh "gone". 31 s later (phonebook
    cache, D24) the UE was rejected: UDR 404 on authentication-subscription (UE log: `CONGESTION`, AMF behaviour).
- Not run: the webui frontend by hand; PDU session 2; CHF charging rows.

## 2026-12-20 — Phase 9.6: phonebook watch (D24 fixed), revoked key latch

- `taconn.Conn.WatchCategory`: one `subscribe_value_updates` stream (contract in the TA proto: writes after the
  subscription, best effort, `access_lost` last). `Conn` latches after the first UNAUTHENTICATED and refuses later
  calls itself (TA doc "Timing": no retry with a revoked key).
- `directory.Watch` / `StartWatch`: forget each written `ue-map/<SUPI>` at once; drop the whole cache when a
  stream starts and ends; subscribe again after the retry interval; stop on unauthenticated, invalid argument or
  config. UDR (`tasdkdb.Connector`) and PCF (`tadata`) start it after connect and stop it in `Close`; errors go to
  `[tasdk] phonebook watch:` warnings. TTL kept as a guard.
- Container lab (UDR, PCF rebuilt): no watch warning at start. Create (webui API), registration, PDU session 1,
  ping; delete; the same UE registered **1 s after the delete** was rejected (UDR 404 on
  authentication-subscription). Before: about 30 s (9.7 run).
- Second run with a body whose slice 112233 data uses DNN `internet` (also in the SM policy data): PDU sessions 1
  and 2 up (`uesimtun0`, `uesimtun1`), ping through session 2 3/3. The 9.7 failure of session 2 was the scratch
  data, as suspected.
- Checks: tasdk gofmt, vet, `go test -race ./...`, golangci-lint 0; UDR, PCF build, vet, race tests, lint 0
  (`tasdkdb`, `pkg`; `tadata`, `pkg`).
- Not tested: an actual key revocation in the lab; a stream that the TA closes (only in the unit test).

## 2026-12-20 — Phase 9.8: legacy code removed

- `taconn`: `LegacyAuth` removed from the package; the plaintext fake TA in `conn_test.go` keeps a test-only
  `idBinAuth` (same `id-bin` form). `Conn.AddOwner` removed (only `MTLSAuth.establish` calls the RPC).
- `tastore.decode`: empty bytes = not found (D42); an envelope with data = the record; anything else
  `ErrBadValue` (raw JSON, `""`, `null`, `{"del":true}`). `encodeTombstone` and the envelope's `del` field are gone.
  `directory`: only `{"ownerId",...}` entries (bare numbers refused). D5 marked superseded.
- `interop/interop_test.go` (legacy listener) deleted; `mtls_test.go` keeps its two helpers.
- Checked first on the operator lab (scratch reader with UDR's key, no SUPIs printed): the core's phonebook
  category held 6 values, all empty (deleted). No tombstones or raw values that the stricter reader would refuse.
- Tests: legacy cases removed or turned into "refused" cases; UDR's connector tests seed envelopes (`seed`).
- Checks: tasdk gofmt, vet (also `-tags interop`), `go test -race ./...`, golangci-lint 0 (also `--build-tags
  interop`); UDR, PCF, webconsole vet and race tests ok; UDR `tasdkdb` lint 0.
- Not run: the interop mTLS tests against the operator lab; the container lab after this change.

## 2026-12-20 — Phase 9.9: UE takeover (TA doc step 3); D43

- `didservice.AddKey`, `taconn.PublicKeyMultibase`; lab tool `tasdk/cmd/ue-takeover` (see tasdk.md).
- Run in the container lab: create (webui API) → owner 7, home DID `...:ue:ad49...`; `ue-takeover` in 1.6 s: TA
  first refused the new key (`not an authentication key`, document not refreshed yet), then `[DID-REFRESH] keys
  #ue` and the retry got owner 7, same as the phonebook. UE registration after that: accepted, PDU sessions 1
  and 2 up, ping 2/3 (first lost, as always).
- Delete after the takeover answered 500: `tastore list owner=7 cat=0x03 key="\x00": bad value`. Cause: the TA
  writes `[0]=[0]` into each category it creates (`trust-anchor/src/api/rpc.rs`, `add_owner`); before 9.8
  `provision.Delete` listed it as legacy data and overwrote it with an empty value. Fix: `tastore.List` skips the
  key (D43). After rebuild: delete 204, home DID deleted, UE rejected.
- Checks: tasdk gofmt, vet, `go test -race ./...`, golangci-lint 0.
- Not run: lowering the UE's trust in the core after the takeover (TA doc: then the core cannot read the data;
  known limit there).

## 2026-12-20 — D39 measurement: cross-owner write cost

- Scratch program as `#udr` (core owner 1) on the operator lab (host, `127.0.0.1:9446`). One subscriber owner made the
  real way (`provision.HomeDIDs`: owner 8). Per target 200 sequential writes (~120-byte envelope) and 200 reads of
  one key, two interleaved rounds; first: core's own category 0x7f, second: the subscriber's category 3 via the
  admin link.
- Round 1 (warm): own write mean 203 µs, p50 186, p95 324; subscriber write mean 198 µs, p50 180, p95 339.
  Reads: own p50 188 µs, subscriber p50 177 µs. Round 0 was slower for the own owner only (first target, warm-up).
- Result: no measurable cost of the per-write permission check at this scale. D39 updated; the volatile data
  stays where it is.
- Limits: one client, one link, sequential calls, TA on the same host; not measured under parallel load or with
  many owners. Clean-up: both test keys emptied, the home DID deleted (owner 8 stays, the TA keeps owners).

## 2026-12-20 — Lab test: revoking `#udr` (D44); doc clean-up

- Container lab, one new subscriber, baseline registration with two PDU sessions and ping ok.
- `#udr` removed with `scripts/core_did_document.py pcf webconsole ...` (TA doc procedure). The TA revoked
  UDR's connection within 1 s. Registration failed (`CONGESTION`: UDR 500).
- Run 1, no UDR call in the 10 s grace time: UDR saw only `Unavailable` (the TA drops the handshake).
  `#udr` put back: UDR recovered by itself, registration ok again.
- Run 2, registration 1 s after the revocation: UDR got `UNAUTHENTICATED`, the latch fired, the phonebook
  watch stopped. `#udr` put back: UDR still refused (as designed). After `docker compose restart
  free5gc-udr`: connected, registration with two PDU sessions ok.
- Afterwards: the DID document is byte-identical to the backup; the subscriber is deleted (204).
- Docs: stale legacy wording fixed in `PLAN.md` (history note), `go-concepts.md`, `tasdk.md` (startup
  check is `add_owner`); `notes/trust-anchor.md` sections 8-9 and `notes/tandem.md` table rewritten.
- Not tested: revoking `#pcf` or `#webconsole`; a revocation the DID service cannot report to the TA (T + A).

## 2026-12-22 — Code-review findings fixed (D45)

- `tastore.List`: no read link = `ErrDenied` (probe `Read` of `"\x00"` on an empty answer); `MemBackend.Unlink`;
  `provision.apply` waits for the link before it lists (`untilLinked`, shared with `put`). Tests: `TestList`
  (linked empty, unlinked), `TestCreateWaitsForTheLinkBeforeListing` (fails without the retry).
- `tastore.Clear` (raw, no decode, skips empty keys and `"\x00"`); `provision.Delete` uses it and skips
  categories without a link. Tests: `TestClear`, `TestDeleteValuesTasdkDidNotWrite` (2 cases).
- `MTLSAuth.establish`: `add_owner` errors keep their kind. Test: `TestMTLSAddOwnerErrors` (INTERNAL retried,
  UNAUTHENTICATED not).
- `DialWithRetry` comment corrected (a rejected key is retried, D44).
- `provision.create`: undo (GPSI entry, home DID) after any failure past `NewOwner`. Test:
  `TestCreateGivesUpAndRegistersNothing` (fails on the old code: GPSI left, DID not retired).
- UDR `tasdkdb.Problem`: generic Detail (UDR commit). Test: `TestTAErrorDoesNotLeakTheSUPI` also checks for
  TA internals.
- `internal/redact` (moved from `directory`); `HomeDIDs` errors hide the home DID's `<id>`. Test:
  `TestHomeDIDsGivesUpAfterWait`.
- Checks: tasdk gofmt, vet, `go test -race ./...`, golangci-lint 0; UDR `tasdkdb` + `processor` tests, lint 0;
  PCF `tadata` tests, lint 0; webconsole `WebUI`, `webui_service` tests. Not run: the container lab.

## 2026-12-22 — `docker/Makefile` for the container lab

- Plain shortcuts for the core's docker commands; the TA's lab is started by hand. Plain `make` lists them.
- `TA_DIR` in `compose.yaml` sets the path of trust-anchor; `.gitmodules` has relative URLs instead of an SSH
  alias (checked with a fresh public clone).
- Run: `up`, `status`, `logs`, `ue` with an unknown IMSI (rejected), `ue-stop`. Dry run only: `down`,
  `restart`, `clean`.

## 2026-12-22 — Second code review: 22 findings fixed (D46)

- tasdk: `RemoveOtherGPSIs`; Create after a lost phonebook answer; GPSI refused as SUPI; `limit_` key rule removed
  (nothing could ever write it); receive limit and keepalive in `taconn.Dial`.
  Tests: `TestDeleteWithUnreadableIdentity`, `TestCreateRegisterAnswerLost`, `TestFailedPutDoesNotBlockGPSI`,
  `TestGPSIAsSUPIIsRefused`, `TestListCategoryLargerThanGRPCDefault`.
- UDR: PUT replaces; sm-data list of one PLMN only; usage-monitoring PATCH; error answers.
  Tests: `TestPutReportsExistedAndReplaces`, `TestGetManySmDataOnlyThisPLMN`, `TestSmDataPatchStoresUsageMonData`,
  `TestTAFailureIs500WithoutInternals`.
- PCF: no panic on missing charging data, precedence or `qosRef`. Test: `smpolicy_internal_test.go`.
- Webconsole: login and tenant check, POST without GPSI, bulk GPSIs, PUT by GPSI, live SQN, unreadable
  subscribers, shutdown. Tests: `subscriber_handlers_internal_test.go`, `webui_init_internal_test.go`.
- Checks: gofmt, vet, `go test -race ./...` in tasdk, UDR, PCF and webconsole `backend`; golangci-lint 0 (UDR
  `processor`: the 4 old findings).
- Not run: the container lab, the interop tests, keepalive against a TA host that disappears.

## 2026-12-23 — Third code review: 10 of 11 findings fixed (D47)

- tasdk: `Delete` keeps the tenant record until the home DID is gone; `tastore.Clear` takes keys to keep.
  Test: `TestDeleteRetryAfterFailedRetire`.
- UDR: influence data of a slice without SD. Test: `TestBuildSnssaiMatchList`.
- PCF: 500 when the TA fails (`readProvisioned`), no panic when UDR fails (`readInfluenceData`) or when an influence
  notification meets charging data without a method (`setChargingMethod`, no own test). Tests: `TestReadProvisioned`,
  `TestCreateSmPolicyFailsWithoutTA`, `TestReadInfluenceDataUDRFailure`. `tadata.SetReader` is for tests.
- Webconsole: row `incomplete`; tenant delete 409; registered UEs of a tenant from the TA; a delete removes only the
  subscriber's own CDR file; password change. Tests: `subscriber_handlers_internal_test.go`. The MongoDB steps of the
  password change and of the tenant delete have no test (no MongoDB in the unit tests).
- Frontend: several subscribers get consecutive GPSIs; IMSIs keep leading zeros (`001...` lost them);
  current password field. Test: `utils.test.ts` (`incrementId`).
- Checks: gofmt, vet, `go test -race ./...` in tasdk, UDR, PCF and webconsole `backend`; golangci-lint 0 (UDR
  `processor`: the 4 old findings); frontend vitest and `vite build`.
- Not run: the container lab, the interop tests, the changed pages in a browser.
