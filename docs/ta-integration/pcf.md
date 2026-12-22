# What changed in PCF (phase 10)

PCF builds a PDU session's policy (PCC rules, QoS, charging) from three lists that the webconsole
keeps per subscriber: **flow rules, QoS flows, charging data**. Upstream PCF read them from MongoDB
directly, not through UDR. Since phase 10 it reads them from the TA (decisions D36).

## Files

| File (in `free5gc/NFs/pcf/`) | What |
|---|---|
| `internal/tadata/tadata.go` | Connect to the TA; `QosFlows`, `FlowRules`, `ChargingData` (MongoDB-shaped documents) |
| `internal/sbi/processor/smpolicy.go`, `notifier.go` | The five MongoDB reads replaced; old lines kept as `[MONGO REMOVED]` comments |
| `pkg/factory/config.go` | `trustAnchor` section (required): `addr`, `keyFile`, `did`, `taDid` (`taconn.MTLSConfig`); optional `callTimeout`, `phonebookCacheTtl` |
| `pkg/service/init.go` | Connect to the TA **before** NRF registration; close after the server stops |

The shape of the documents comes from `tasdk/policydata`, shared with the webconsole's charging page.

## Two kinds of charging data

| | Provisioned charging data | Per-session copy |
|---|---|---|
| Written by | webconsole | PCF, at each PDU session (adds `ratingGroup`) |
| Changed by | the operator | CHF, on **every** credit-control request (`quota`) |
| Deleted by | webconsole | PCF, when the session ends |
| Stored in | **TA** (`chargingDatas_<plmn>`) | **MongoDB** `policyData.ues.chargingData` (unchanged) |

Why the per-session copy stays in MongoDB: every TA write adds a permanent entry to the audit log (a
SHA-256 hash of the value, chained to the previous version: `src/state/mod.rs`; `trust_anchor.proto` has no
delete RPC). A quota counter written per credit request would grow the audit log without end. This is open decision 3
("volatile context"), settled for charging by D36.

So **CHF is unchanged**: it only ever read the per-session copies (`NFs/chf/pkg/abmf/abmf.go:132`,
`pkg/rf/rating.go:160`, filter `ueId` + `ratingGroup`).

## Request flow (SM policy create)

1. `SMF -> PCF: Npcf_SMPolicyControl Create` → `HandleCreateSmPolicyRequest` (`smpolicy.go`).
2. `PCF -> TA`: phonebook SUPI → owner, then `qosFlows_<plmn>`, `flowRules_<plmn>`, `chargingDatas_<plmn>`
   of all PLMNs (`tadata` → `policydata.Reader.Read`), matched by S-NSSAI and DNN, case ignored
   (as MongoDB collation strength 2).
3. `PCF -> MongoDB`: the per-session copy of the matched charging data, with a new `ratingGroup`
   (unchanged upstream code).
4. `CHF -> MongoDB`: reads and updates that copy (unchanged).

## Behaviour kept and changed

- Same answer when nothing matches: no documents, or `nil` for charging data (as `RestfulAPIGetOne`).
- Changed (D47): a TA error rejects the session (500 `SYSTEM_FAILURE`), before PCF changes any state
  (`readProvisioned` in `smpolicy.go`). Upstream logged the MongoDB error and went on without the lists, so
  the session had no charging. If UDR cannot answer the influence-data query, PCF goes on without it.
- Kept: an influence-data notification for a running session (`notifier.go`) only logs a TA error; the new
  rule then has no charging.
- Changed: upstream's charging lookup could return a per-session copy of an **earlier** session (its
  filter did not exclude `ratingGroup`), and the new session then started from that session's
  remaining quota. Now it always starts from the provisioned data.
- Changed (D46): a flow rule without flow-level charging data, or with precedence or `qosRef` 0, no longer
  panics. The rule then has no charging; a missing number counts as 0 (`numberIn` in `smpolicy.go`).
- Kept: a flow rule filter with one port (`"1.1.1.1/32 80"` instead of `80-80`) still panics
  (`strings.Split(tokens[1], "-")[1]` in `smpolicy.go`).
- PCF does not start without `trustAnchor.addr`, and stops starting if the TA refuses its owner.
  Like UDR, the process then exits with code 0 (upstream `Start()` pattern).

## Tests

`internal/tadata/tadata_test.go` (fields and number types as `smpolicy.go` reads them, slice- and
flow-level charging, unknown subscriber, not connected), `pkg/factory/config_test.go`. `smpolicy_internal_test.go` tests the handler's
helpers for missing fields. The handler itself has no unit test (upstream has none); it is covered by the container lab: on 2026-12-10 a
subscriber with no MongoDB data got its PDU sessions, and PCF wrote per-session charging rows whose
method and quota came from the TA (LOG.md, container-lab.md).
