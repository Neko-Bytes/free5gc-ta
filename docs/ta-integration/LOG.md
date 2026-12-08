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
