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

**D5. New code reads old data.**
Why: UDR and the webconsole can move to tasdk at different times, with the data already in the TA.

**D6. Schema v1 keeps the key names of provisioned data and fixes broken keys.**
Why: existing subscribers stay readable. Keys that collided or never matched in the old code are
only written by UDR at runtime, so fixing them loses nothing important.

**D7. UDR never creates TA owners.**
Why: an unknown SUPI in a PUT must not create a permanent owner; with mTLS (phase 8) UDR could
not even do it. Creating subscribers is the webconsole's job.

**D8. TA errors are 500, never 404.**
Why: a TA outage must not look like "subscriber has no data".

**D9. PUT merges like MongoDB's `$set`; PATCH uses the same JSON-Patch library as the Mongo path.**
Why: one upstream handler uses PUT as a partial update (`processor/default.go`, UePolicySet patch);
behaving like MongoDB keeps upstream handlers correct.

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
removed because nothing used it; mTLS waits for phase 8.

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
