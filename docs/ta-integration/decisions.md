# Decisions and why

Each entry: what we decided, why, and what we did not do.

**D1. One shared module `tasdk` instead of a client per NF.**
Why: UDR and the webconsole had two copies of the client that had already drifted apart
(different tombstones, different owner creation). Not done: keep fixing both copies.

**D2. Build on the old branch, not from upstream main.**
Why: the `DbConnector` seam, configs and webconsole call sites already exist there, and the old
code is a working reference. A clean history can be made at the end.

**D3. UDR keeps its `DbConnector` interface; the handlers stay unchanged.**
Why: upstream free5gc updates then merge with few conflicts. The translation from MongoDB terms
lives in one place (`tasdkdb`). Not done: rewrite handlers to typed methods.

**D4. Every value is stored in an envelope `{"tasdk":1,...}`.**
Why: one clear tombstone, a format version for future changes, readable records in the TA web UI.
The marker is `"tasdk"`, not `"v"`, because an old record could have its own `"v"` field.
Cost: the old connector cannot read new values (switching back is one-way for new writes).

**D5. New code reads old data.** *Superseded 2026-12-20 by D41 (PLAN.md 9.8): tasdk reads only its
own envelope; the pre-tasdk forms are refused (`ErrBadValue`).*
Why: UDR and the webconsole can move to tasdk at different times, with the data already in the TA.

**D6. Schema v1 keeps the key names of provisioned data and fixes broken keys.**
Why: existing subscribers stay readable. Keys that collided or never matched in the old code are
only written by UDR at runtime, so fixing them loses nothing important.

**D7. UDR never creates TA owners.**
Why: an unknown SUPI in a PUT must not create a permanent owner; with mTLS (phase 9) UDR could
not even do it. Creating subscribers is the webconsole's job.

**D8. TA errors are 500, never 404.**
Why: a TA outage must not look like "subscriber has no data".

**D9. PUT merges like MongoDB's `$set`; PATCH uses the same JSON-Patch library as the Mongo path.**
Why: `mongoapi.RestfulAPIPutOne` is a top-level `$set`; behaving like MongoDB keeps upstream handlers
correct. **Correction (2026-12-10):** the reason given before ("UePolicySet patch uses PUT") described
the fork's rewritten handler. Upstream uses `RestfulAPIMergePatch` there; it is a merge patch again
(D26).

**D10. A lock per key inside the process for read-modify-write.**
Why: two parallel SQN updates must not lose one. Limit: the TA has no conditional write, so this
does not protect across processes.

**D11. UDR connects to the TA before it registers at NRF.**
Why: once registered, other NFs send requests; they would all fail without the TA. Also needed
later for containers, where all services start at the same time.

**D12. UDR's old `internal/ta-pb` replaced by `tasdk/pb`.**
Why: two copies of the same proto in one binary make Go's protobuf library panic at startup.

**D13. No `localhost` default for the TA address in the new mode.**
Why: in a container, `localhost` is the container itself; a silent wrong default is worse than a
clear startup error.

**D14. Keep it small.** Only what a current phase needs is built. Example: `MemBackend.Raw` was
removed because nothing used it; mTLS waits for phase 9.

**D15. Delete order: data first, phonebook entry last.** (Changed from the first plan, which had
the phonebook first.) Why: if a step fails, the entry still points to the owner, so a retry can
finish the job. With the phonebook first, the owner ID would be lost and the data left behind.
This is also the order in the TA guide (step 2).

**D16. One smData item per network slice.** Why: the old code stored only the first slice, so
PDU sessions on other slices had no data (notes M1). The UDR finds the items with the list prefix
it already uses; no UDR change was needed.

**D17. `provision` checks all input before `AddOwner`.** Why: an owner can never be deleted, so bad
input must not cost one.

**D18. Keep `tasdk` separate from TANDEM's `taclient` (for now).** Why: we have no read access to
`sdr/free5gc-ta` (2026-12-08), and the user chose to continue. Their documented design is kept in
mind: phonebook value = owner ID + home DID, deletes write empty values, data in categories 3/4.
*2026-12-10: access granted; superseded by D28. Checked against their code:
categories 3/4 match, but their phonebook field is `did` (ours `homeDid`) and our deletes write a tombstone
envelope, not an empty value (`notes/tandem.md`, section 4).*

**D19. Webconsole: TA first, then MongoDB; a TA error stops the request.** Why: before, TA errors
were only logged and the UI said "created". Now the user sees the error, and MongoDB is not
changed, so a retry starts from the same state.

**D20. Webconsole connects to the TA in the background.** Why: the UI (users, tenants, charging)
must work while the TA starts. Subscriber changes answer 503 until the TA is connected.
UDR is different (D11): without the TA it cannot answer anything, so it waits before NRF.

**D21. `trust-anchor` is the name of the tasdk connector; `trust-anchor-sdk` is an alias.**
Why: with the first connector gone, two names for "TA" would only confuse. Using the old name
means existing config files (and `config/udrcfg.yaml`) keep working unchanged. The alias keeps
configs from phases 5-6 working. Not done: reject `trust-anchor-sdk`.

**D22. The integration tests provision subscribers through the webconsole's code path.**
`test/trustanchor.go` builds a `WebUI.SubsData` and calls `WebUI.TaSaveSubscriber`. Why: one place
defines how a subscriber looks in the TA (collections, smData item IDs, DNN escaping); the e2e test then
checks the data production writes. Not done: a second copy of that mapping in `test/`.
MongoDB seeding stays: PCF and CHF read flow rules, QoS flows and charging data from MongoDB directly.

**D23. Submodule pointers follow the parent's upstream release; our forks merge the matching upstream tag.**
Why: upstream's `test/` and `config/` are written for the NF versions of the same release. Mixing
releases broke the test build and NF config validation (LOG.md 2026-12-10). When upstream moves: merge
the release into the parent, check out every submodule at the release pointer, merge the release tag
into `NFs/udr` and `webconsole`, then commit. Check with
`git ls-tree -r <release> | awk '$2=="commit"'` against `git submodule status`.
Not done: patch upstream's tests or configs to fit older NFs.

**D24. Known limit: the UDR phonebook cache after delete + re-create (until phase 9).**
*Fixed 2026-12-20 (PLAN.md 9.6): UDR and PCF follow the phonebook with `subscribe_value_updates`
(`directory.Watch`) and forget a written SUPI at once. The TTL below stays as the guard for the time
without a stream (the TA delivers best effort).*
If the webconsole deletes a SUPI and creates it again (new owner) while the UDR still caches the old
owner (up to `phonebookCacheTtl`, default 30 s): reads give 404 DATA_NOT_FOUND (tombstones), PATCH (e.g.
SQN) fails (the upstream handler answers 500 MODIFY_NOT_ALLOWED,
`processor/authentication_data_document.go:31-36`), and PUT writes into the old, dead owner (lost). A plain delete only gives 404s.
Why accepted: operator action, bounded by the TTL; the real fix is push invalidation
(`subscribe_value_updates`, phase 9). Not done: a retry-on-404 or uncached writes: they cost a TA
read per request and still miss PUTs and empty lists. Lower the TTL if this matters before phase 9.

**D25. The connector honours the collation strength the handler passes.**
`GetManyFromDBWithArg`: `COLLATION_STRENGTH_DEFAULT` = exact, `COLLATION_STRENGTH_IGNORE_CASE` =
`strings.EqualFold` in `filter.go`; any other strength is an error. Why: upstream asks MongoDB for
case-insensitive matches (e.g. slice SD: the SMF sent `fedcba`, the subscriber has `FEDCBA`;
TestRegistration failed with "SessionManagementSubscriptionData from UDM is nil"). `GetDataFromDBWithArg`
needs nothing: a record is found by its key, and key parameters have one spelling.

**D26. UDR handlers differ from upstream only by `mongoapi.X(...)` → `p.X(...)`.**
Why: the pre-tasdk Mongo removal rewrote handlers and changed behaviour on the way (dropped collations,
merge patch → `$set`, patch on the whole record instead of one field, delete errors swallowed). The
semantics now live in `DbConnector` (both backends) and are tested there. When upstream adds a
`mongoapi` call: add the matching `DbConnector` method, do not rewrite the handler.
Deliberate differences from `mongoapi`, documented in the code: RFC 7396 `null` removes a field (Mongo's
`$set` keeps it); `JSONPatchExtendDataToDB` writes the patched field back into the field (Mongo writes
its contents to the top level, which the GET handler never reads).
Not done: fix upstream bugs in handlers (204 after a failed PUT; SmData PATCH missing `return`).

**D27. `tastore` writes nothing when nothing changes.** `Put` and `Update` compare the new data with the
stored live record (same type, JSON-equal). Why: every TA write is a permanent audit-log entry, and every
writer (UDR PUT/PATCH, webconsole save, phonebook) goes through `tastore`, so the rule lives there once.
Legacy (pre-envelope) values are rewritten once. Numbers are compared as text (`1` ≠ `1.0` → write).

**D28. `tasdk` is an independent implementation, separate from TANDEM's `sdr/free5gc-ta` (final).**
Decided by the user 2026-12-10, after reading the fork. `sdr/free5gc-ta` is TANDEM's implementation, not
ours. `tasdk` is a restructuring of the TA integration in free5gc. It does not build on, merge with, or
stay data-compatible with `taclient`. Consequences:
- The value format (envelope, tombstones) and the phonebook field `homeDid` stay. Our TA deployments and
  TANDEM's are separate; nobody points both cores at one TA.
- Phase 9 (mTLS, home DIDs; phase 8 until D29) is our own work against the TA's contract (`trust-anchor/docs/mtls-clients.md`,
  `docs/free5gc-ta-tandem-integration.md`). `taclient` is a reference to read, not a dependency.
  Copying its code needs the user's OK (other people's private code).
- Facts about their fork stay in `notes/tandem.md`, for reference only.

**D29. The end-to-end proof is a container lab, not `test.sh` (2026-12-10, user decision).**
gNB and UE run as containers (UERANSIM first), next to the core and the TA on Docker networks, built on
upstream `free5gc-compose` pinned at `887b9a1` and never edited; our changes live in `docker/` in the fork
as an `include` + override (PLAN.md phase 8). Why: `test.sh` builds its own network namespaces and runs the
gNB and UE inside the Go test, so it is not the deployment we want to prove; its data path also depends on
host state (gtp5g build, leftover `upfgtp` links). The core against the real TA is already shown in-process
(third TestRegistration run). Consequences: phase 8 = container lab, mTLS moves to phase 9; `test.sh` and the
TA seeding in `test/` stay usable but are not a gate. Note: the containers still use namespaces (Docker
creates them), and the UPF still needs gtp5g on the host kernel.

**D30. ~~Tenants stay in MongoDB; the TA subscriber list is filtered through MongoDB~~ Superseded by D35 (2026-12-10).**
A tenant is management data of the webconsole (logins, tenants), not subscriber data, and changes with
administration; every TA write is permanent. `GET /api/subscriber` takes the rows from the TA and keeps a
row for a non-admin only if MongoDB's `amData` row has the user's `tenantId` (fail closed; MongoDB error =
500). Before, the TA list ignored tenants: a tenant user saw every tenant's subscribers (code review of
2026-12-10).

**D31. Deleting a subscriber in one PLMN deletes the whole subscriber in the TA.** Upstream's MongoDB
delete for one (SUPI, PLMN) also removes `authenticationSubscription`, the policy data and the GPSI map,
which are per SUPI: the subscriber cannot register in any PLMN afterwards. A per-PLMN delete in the TA
would leave a subscriber without credentials. Not done: per-PLMN deletion of PLMN-scoped records only.

**D32. UDR refuses `dbConnectorType: mongodb`.** The Mongo connect is removed in this fork, so a
`mongodb` UDR started, registered at NRF and failed every request. The Mongo connector code stays: upstream
has it (`internal/database`, since 2024), and deleting it would conflict at every upstream merge. To compare
with upstream behaviour, run the upstream image (`free5gc/udr:v4.2.3`, container lab).

**D33. Rules from the code review of 2026-12-10 (apply to all later work).**
- A sequence of TA writes that belongs together (check, then create) is serialized per key
  (`internal/keylock`) and has a parallel test; a single-call test is not enough.
- A cache that a delete must invalidate is invalidated after the delete, and in-flight reads must not
  re-fill it (`directory` `gen`).
- An assumption about the TA's answer (gRPC code, empty value) cites the Rust handler, and the fake TA
  in the tests answers the same way.
- Every config duration rejects values without a unit; every connector type that cannot work is refused
  at startup.
- No SUPI or key in error texts, logs or HTTP answers of our code; owner IDs are fine.
- Every fix is checked by breaking it once: the new test must fail without the fix.

**D34. The GPSI index lives in the TA, next to the phonebook (2026-12-10).** Key `gpsi-map/<GPSI>` →
`{"supi"}` (core owner, category 0x10), plus the subscriber's `identityData` record `{"ueId","gpsi"}`.
`provision` keeps both in step (`Data.GPSI`): it claims a new GPSI before any data write (a GPSI of
another subscriber costs no owner and writes nothing), and releases an old one after the new data is
written; Delete releases it first. UDR resolves a GPSI only for identity data, because MongoDB stored
all other data by SUPI. Why not MongoDB: the core (UDR) must answer identity queries, and it reads only
the TA. No cache: only identity queries use the index, and a stale answer would name the wrong subscriber.

**D35. The tenant of a subscriber is a TA record (2026-12-10; supersedes D30).** Record
`webconsole.tenant` = `{"tenantId"}` in the subscriber's owner. POST writes the creator's tenant; PUT and
PATCH keep it (as the MongoDB PUT did with `claims == nil`). The subscriber list needs only the TA. Cost: a
tenant change is a permanent TA write; tenants of a subscriber rarely change. The tenants themselves and
the users stay in MongoDB (D37).

**D36. PCF reads the provisioned policy lists from the TA; per-session charging rows stay in MongoDB
(2026-12-10).** PCF read flow rules, QoS flows and charging data from MongoDB directly (not through UDR),
so the webconsole had to keep a MongoDB copy. Now PCF reads them through `tasdk/policydata` (MongoDB
document shape kept; PCF code unchanged except the five calls). PCF's per-session copies of charging data
(with `ratingGroup`) stay in MongoDB: CHF updates them on every credit request, and every TA write is
permanent (open decision 3, settled for charging). CHF needs no change. Alternatives not taken: Nudr has
no resource for these free5gc-specific lists (general knowledge, not checked in `specs/`); per-session
rows in the TA (audit log grows per credit request).

**D37. The webconsole keeps subscriber data in the TA only (2026-12-10).** All MongoDB reads and writes
of subscriber data in the webconsole are commented out (`[MONGO REMOVED]`), not deleted (upstream merges,
easy comparison). Old MongoDB-only subscribers are copied once with `webconsole --migrate-mongo-to-ta`
(markers prevent a second copy). MongoDB keeps: users (bcrypt hashes), tenants, profiles; PCF's per-session charging rows (D36); migration
markers. *Correction 2026-12-10 (D39 research):* the reason first given here, "the TA cannot erase old
versions", was wrong. The TA keeps only the current value; for each old version it keeps a SHA-256 hash in
the audit log (`trust_anchor.proto` `History`), and an overwrite with an empty value erases the value.
What the TA cannot remove are owners and the hash entries. The decision stands for these reasons: login
must work while the TA is down (the webconsole connects to it in the background); users, tenants and
profiles are management data of the webconsole, not subscriber data, so the TA's owner and DID model adds
nothing for them.
The integration test harness still seeds MongoDB, only to keep two upstream asserts green.

**D38. Container lab: a new SUPI per run; the TA's volumes are never wiped (2026-12-10).** The TA keeps
every owner for ever, so re-provisioning a SUPI adds owners. A fresh TA volume per run would avoid that,
but the TA's MySQL/Trillian volumes belong to the TA's own compose project, which the interop tests and
the phase 5/6 runs also used (LOG.md); wiping them would lose that history. A new SUPI per run (`nr-ue -i`) costs nothing and keeps old runs auditable.

**D39. UDR's volatile data stays in the TA, in the subscriber's owner (2026-12-10; settles open decision 3
for UDR).** Volatile = AMF/SMF/SMSF registrations (`contextData.*`), authentication status, and the SQN
inside the authentication subscription. The lab measured 3 TA writes per successful registration (SQN
PATCH, authentication-status PUT, amf-3gpp-access PUT). SDM and EE subscriptions are not in the TA: UDR
keeps them in RAM (`NFs/udr/internal/context/context.go:65`), as upstream.
Alternative not taken: the UDR/core owner's space. It needs no grant and no per-write check, but (1) the
SQN and the authentication status must stay with the subscriber's authentication data, so UDR needs write
access to every subscriber owner anyway; (2) the serving AMF and the PDU sessions are data about the UE, and
the TA design lets the UE take over its owner and decide who sees its data
(`trust-anchor/docs/free5gc-ta-tandem-integration.md`, step 3); (3) deletion already walks the subscriber's
categories. The write volume is the same in both. Out of the TA (RAM or MongoDB in UDR): rejected, state
lost on restart or MongoDB back in UDR.
Measured 2026-12-20 (operator lab, LOG.md): a write into a subscriber's owner through the admin link costs
the same as one into the core's own owner, about 0.2 ms (p50 ~185 µs, p95 ~340 µs, 200 sequential writes
each); reads too. So cost is no reason to move the volatile data. Still open, as a trust-design question
and not a cost one: whether the context data gets its own category (for example 0x02 inside the subscriber owner, within
the admin-linked categories 1-4) so decision functions can treat it apart from K/OPc. Writes of an unchanged value
are already skipped (`tastore.Put`/`Update`, `tasdk/tastore/store.go:70-95`), so these 3 writes are real changes.

**D40. UDR answers failed writes like failed reads (2026-12-10).** One mapping,
`database.ProblemFor` → `tasdkdb.Problem`: unknown subscriber 404 USER_NOT_FOUND, missing record 404
DATA_NOT_FOUND, a patch that cannot be applied 403 MODIFY_NOT_ALLOWED (upstream's answer for every PATCH
failure, kept where it is right), else 500. It lives in `internal/database` because handlers know only
the `DbConnector` interface. Why now: the fork no longer follows upstream (upstream code is ours), and
the lab showed a 403 for a deleted subscriber where a 404 is expected (TS 29.504; general knowledge, the
spec is not in `specs/`). Alternative not taken: a method on `DbConnector` (every connector, also the
unused MongoDB one, would need it).

**D41. The TA repo is the specification; legacy goes (2026-12-20, user decision).** This fork is a research
testbed for the trust anchor. tasdk follows what the TA repo defines for a core (`config/TANDEM-core`,
`deploy/tandem-lab-operator/`, `docs/free5gc-ta-tandem-integration.md`, `docs/mtls-clients.md`) and adapts
when the TA changes; a deviation from those docs is a question for the TA team, not a workaround here. The
legacy listener path (`LegacyAuth`, `ownerId`, legacy-format readers) is removed once the target runs, not
kept as a fallback. Lab and test data of the old `config/TA` lab are not migrated (the TA cannot move an
owner to a home DID); the old lab stays as it is (D38). `--migrate-mongo-to-ta` is removed: no subscriber
data is left in MongoDB. `test.sh` is not maintained. Supersedes D5 (a new TA holds no legacy values).

**D42. A delete writes empty values, as the TA documents (2026-12-20; supersedes the tombstone in D4).**
`docs/free5gc-ta-tandem-integration.md` step 2: overwrite every entry with an empty value, then delete
the home DID at the DID service, then empty the phonebook entry. The envelope stays for live values (the TA
does not define a value format).

**D43. The TA's category key `[0]` is the TA's, not ours (2026-12-20).**
When the TA creates an owner it writes key `[0]` = value `[0]` into category 0 and into each admin data
category 1-4 (`trust-anchor/src/api/rpc.rs`, `add_owner`). `tastore.List` skips that key, so no caller
decodes, changes or deletes it. Why: before, `provision.Delete` listed it as "legacy data" and overwrote it
with an empty value on every subscriber delete; after 9.8 the strict reader refused it and the delete failed
(500). Seen in the lab on the UE-takeover run. Subscribers deleted before this fix have the key emptied;
they are gone anyway.

**D44. A revoked NF key: two client-side outcomes, and we keep the TA's rule (2026-12-20).**
Tested in the container lab: `#udr` removed from the core's DID document as in the TA's
`docs/did-service.md`, "Revoking an NF key". The TA revoked UDR's open connection within 1 s
(`[DID-REFRESH] revoked the connection ... closed in 10 s`), and every registration failed from then on.
What UDR sees depends on timing:
- A call inside the 10 s grace time gets `UNAUTHENTICATED` ("... is no longer an authentication key of
  ..."). The latch in `taconn` (9.6) then refuses every later call, and the phonebook watch stops. With the
  key back in the document, UDR stays refused until it is restarted. Seen in the lab.
- No call in that time: the TA closes the connection, and gRPC reconnects. The TA finishes TLS, checks
  the DID, and drops the TCP connection without a TLS alert or gRPC status
  (`trust-anchor/src/api/mtls.rs`, `incoming`/`handshake`). The client sees `Unavailable` ("connection
  reset", "server preface"), the same as a TA that is down, and keeps retrying. With the key back, UDR
  recovered by itself about 7 s later. Seen in the lab.
Decision: keep the latch. The TA's integration doc says a client must not retry after `UNAUTHENTICATED`,
and TANDEM's `taclient` does the same (`ErrRevoked`). We do not guess "revoked" from a reset connection:
that would be a heuristic on transport errors. Open question for the TA team: should the TA send a TLS
alert (or another signal) when it rejects a certificate at the handshake, so clients can tell a revoked
key from a TA that is down?

**D45. Code-review findings of 2026-12-20, fixed against the TA's rules (2026-12-22).**
A `/code-review` of tasdk against the TA found eight issues; each was checked in the code of both sides first.
- `tastore.List` took the TA's empty answer without a read link (`get_category`) as "no records". After a
  UE lowers its trust, PCF would get empty rule lists and UDR would answer 200 with nothing. Now an empty
  answer gets a probe `Read` of the TA's category key `"\x00"` (D43): the TA refuses it without a link
  (PERMISSION_DENIED), so `List` fails with `ErrDenied` like `Get`. With a link the list is never empty, so
  the probe runs only for empty answers. `provision.apply` waits for the admin link before it lists, as it
  already did before it writes.
- `provision.Delete` decoded every value, so one value tasdk did not write (e.g. from a UE that took over
  its owner) stopped the whole delete. Now `tastore.Clear` empties every key with a value without decoding
  it, as the TA documents a delete. A category the core has no link to any more is skipped: the core can
  neither read nor empty it, the values are the owner's. The home DID and the phonebook entry are still
  removed, so the subscription ends.
- `MTLSAuth.establish` turned every `add_owner` error that was not UNAVAILABLE into `ErrUnauthenticated`, so
  a TA fault (INTERNAL, the only error the TA documents for `add_owner`) stopped the NF at start. Now the
  error keeps its kind (`mapErr`): INTERNAL is retried, UNAUTHENTICATED is not.
- The `DialWithRetry` comment promised that a rejected identity is not retried. It is (D44): the comment
  now says so. No code change.
- A Create that failed after the new owner left its GPSI index entry (the GPSI was then blocked for every
  other SUPI) and its home DID (published, without a key). Now it removes both, on a context that is not
  cancelled. Not taken: treating a GPSI as free when its SUPI has no phonebook entry. That would hand the
  GPSI of a create still in progress to another SUPI.
- UDR's 500 answers carried the whole error text (owner IDs, keys, the core's DID) to other NFs. Now the
  Detail is generic and the text stays in the UDR log.
- Errors from `provision.HomeDIDs` carried the home DID into the webconsole log. Its `<id>` is now replaced,
  also in DID service URLs. The redaction wrapper moved from `directory` to `tasdk/internal/redact`.
- Not done: upstream UDR's GIN access log writes request URLs with SUPIs (`/subscription-data/imsi-...`).
  It is outside tasdk and the same in every free5gc NF; it needs its own decision.

**D46. Findings of the second code review, fixed (2026-12-22).**
A `/code-review` of the whole tasdk setup listed 22 issues; each was checked in the code first, all held.
Decisions behind the fixes:
- **PUT replaces.** `tasdkdb.PutDataToDB` copied MongoDB's `$set` merge. The openapi models leave out false and
  empty fields, so a PUT could never clear one (`purgeFlag` stayed true after a new registration). HTTP PUT
  replaces the resource; every caller sends the whole resource.
- **GPSI entries are released by SUPI, from the index.** Before, Put and Delete took the old GPSI from the
  identity record. That blocked a delete when the owner had withdrawn category 3, and a failed Put could
  leave an entry nobody found again. Cost: one list of the phonebook category per edit with a GPSI and per delete.
- **A lost answer to the phonebook write** (`Create`, last step): ask the TA. Entry there = success;
  not there = undo; no answer = undo nothing, because the subscriber may be live and needs its home DID.
- **A TA failure is a 500 on every UDR route**, also for lists and deletes (`respondDBError`).
  `DeleteDataFromDB` is removed from `DbConnector`.
- **One unreadable subscriber does not break a list** (link withdrawn, foreign format). It gets a row with
  PLMN `unreadable`; the static IP check and the charging list skip it with a warning. A TA failure still fails the list.
- **Subscriber routes need a login and the right tenant** (webconsole.md). Before, anyone who reached port 5000
  could read K and OPc. Scripts must send the `Token` header.
- **gRPC client:** answers up to 64 MiB (default 4; `get_category` is one message) and keepalive 30 s + 10 s.
  The TA sets no limit on client pings (tonic/h2, read in the code; not tested against a dropped host).
- **Webconsole shutdown** cancels running requests after 3 s and gives them 6 s to undo a half-created subscriber.
- Not taken: compare the submitted SQN with the stored one on save. The form now shows the live SQN, which is enough
  without guessing what the operator meant.

**D47. Findings of the third code review, fixed (2026-12-23).**
A `/code-review` of the code around tasdk listed 11 issues; each was checked in the code first, all held. 10 are fixed.
- **PCF refuses a session when a TA read fails** (500 `SYSTEM_FAILURE`). Before, it logged the error and accepted
  the session without charging, QoS flows or flow rules: traffic nobody bills. All TA reads now happen before PCF
  changes any state (`readProvisioned`). Missing data is still no error. SMF rejects the PDU session with the
  5GSM cause "network failure" (`NFs/smf/internal/sbi/processor/pdu_session.go:239`). Cost: no new sessions while the
  TA is down. Influence data stays optional: if UDR fails, the session starts without it (it panicked).
- **A tenant with subscribers cannot be deleted** (409). Not taken: delete them all in the same request. That
  retires their home DIDs for ever and can stop halfway.
- **`provision.Delete` keeps the tenant record until the home DID is gone.** The order of the TA's document (data,
  home DID, phonebook) stays; only this one record is emptied after the DID. A delete that stops halfway leaves a
  row with PLMN `incomplete`, which the tenant's users can delete again.
- **A password change is for the logged-in user only** and needs the current password. Before, a user could set the
  password of anyone in the same tenant, also of `admin`, and then read every K and OPc.
- An S-NSSAI without SD matches only records without SD (`$exists: false`), as in the sm-data query.
- Not fixed: the FTP login for CDR files is in the source (`webconsole/backend/billing/server.go`,
  `NFs/chf/internal/cgf/cgf.go`). A fix must change CHF in the same step, and CHF is an unmodified submodule.
- Not changed: when UDR **notifies** PCF of new influence data for a running session and the TA read fails, PCF
  still applies the rule without charging (`notifier.go`).
