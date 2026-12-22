# What changed in the webconsole (phases 6 and 10)

The webconsole creates, changes and deletes subscribers. Since phase 10 it does this **in the TA
only**, through `tasdk/provision` (decisions D37). The MongoDB code for subscriber data is commented
out (`[MONGO REMOVED]`), not deleted. MongoDB still holds the webconsole's own data (see "What
MongoDB still holds").

## Files

| File (in `free5gc/webconsole/backend/`) | What |
|---|---|
| `WebUI/ta_subscriber.go` | Subscriber ↔ TA: build records from the UI data, read them back, list, tenant, GPSI, map errors to HTTP |
| `WebUI/api_webui.go` | The subscriber handlers use the TA only; the MongoDB calls are commented out |
| `WebUI/api_verify.go`, `WebUI/api_charging.go` | Static IP check and charging list read the TA |
| `webui_service/trust_anchor.go` | Connect to the TA in the background at start; close at stop; the migration command |
| `factory/config.go` | `trustAnchor` required: `addr`, `keyFile`, `did`, `taDid` (`taconn.MTLSConfig`), optional `callTimeout`; `mongodb` required |
| `ta/`, `ta-pb/` | **deleted** (old client and old stubs; two stub copies would panic at start) |

## What is stored where

| UI data | TA collection (schema) | Key | Category |
|---|---|---|---|
| authentication (UI form) | `...webAuthenticationSubscription` | `webAuth` | 3 |
| authentication (3GPP form, for UDR/AUSF) | `...authenticationSubscription` | `auth` | 3 |
| access and mobility data | `...amData` | `amData_<plmn>` | 3 |
| session management data | `...smData` | `smData_<plmn>/<sst>-<sd>` (**one per slice**) | 3 |
| SMF selection data | `...smfSelectionSubscriptionData` | `smfSelData_<plmn>` | 3 |
| AM policy, SM policy | `policyData.ues.amData`, `.smData` | `amPolicy`, `smPolicy` | 4 |
| flow rules, QoS flows, charging data | `policyData.ues.flowRule`, ... | `flowRules_<plmn>`, ... | 4 |
| GPSI of the subscriber (identity data) | `subscriptionData.identityData` | `identityData` = `{"ueId","gpsi"}` | 3 |
| tenant of the subscriber (D35) | `webconsole.tenant` | `tenant` = `{"tenantId"}` | 3 |
| GPSI index, GPSI → SUPI (D34) | core owner, next to the phonebook | `gpsi-map/<GPSI>` | 0x10 |

`provision` writes the identity record and the GPSI index together (`Data.GPSI`): the UI cannot
change one without the other. The GPSI is the `msisdn-` entry of `amData.gpsis`, as before. A bare `"msisdn-"` (what the UI sends
for an empty GPSI field) means no GPSI, as upstream's `validate()` treated it.

SM policy DNN keys are stored with `.` replaced by `_` (as in MongoDB, as the UDR expects).
The UI gets them back with `.`.

## Request by request

Every subscriber route needs a login token (header `Token`): without a valid one **401**. A user who is not
admin reaches only subscribers of their tenant (D35); another tenant's subscriber answers **404**, like a
missing one (`requireLogin`, `maySeeSubscriber` in `ta_subscriber.go`; D46).

| Request | TA step | On TA error |
|---|---|---|
| `POST /api/subscriber/:ueId/:plmn[/:n]` | `provision.Create` with GPSI and the creator's tenant | 409 exists (any tenant), 400 bad data or `duplicate gpsi`, 503 not connected, 500 other |
| `PUT /api/subscriber/:ueId/:plmn` | `provision.Put` (creates if missing; removed slices are deleted; GPSI moved; tenant kept, on a create the creator's). The path may be a GPSI; an unknown one → 404 | same |
| `PATCH ...` | `provision.Patch`: RFC 7396 merge into the stored records, as MongoDB's `RestfulAPIMergePatch` did; slices replaced; GPSI and tenant unchanged; unknown subscriber → 404 | same |
| `DELETE /api/subscriber/:ueId/:plmn` | `provision.Delete` (all PLMNs, D31; GPSI freed) | data may be gone already; the subscriber stays in the list with PLMN `incomplete` until a retry finishes (D47) |
| `DELETE /api/subscriber` (several) | `provision.Delete` for each | stops at the first error; the ones before it are gone |
| `GET /api/subscriber/:ueId/:plmn` | read from the TA; a GPSI is turned into the SUPI through the GPSI index | not in TA: **404** (was: 200 with empty data from MongoDB) |
| `GET /api/subscriber` | TA rows, filtered by the tenant record (D35). Data the core cannot read: one row with PLMN `unreadable`, so it can still be deleted. No data (a delete stopped halfway): PLMN `incomplete` | 500/503 |
| `DELETE /api/tenant/:tenantId` | reads the list; **409** while the tenant has subscribers (D47). Then MongoDB: users, tenant | 500/503, nothing deleted |
| `GET /api/registered-ue-context` | not admin: AMF's UEs, only those of the tenant's subscribers (D47) | 500/503 |
| `POST /api/verify-staticip` | the other subscribers' slices from the TA (reads every subscriber) | 500 |
| `GET /api/charging-data/:method` | provisioned charging data from the TA, MongoDB shape (`tasdk/policydata`) | 500/503 |

Error answers carry a short cause (`trust anchor error`, `trust anchor not connected`, the input
problem, `duplicate gpsi`, or `<ueId> already exists`), never internal error text. Logs name the
route and the owner, never the SUPI.

`POST /api/change-password` changes the password of the logged-in user (from the token). Body: `currentPassword`,
`encryptedPassword` (the new password in plain text; upstream's field name). Wrong current password: **403** (D47).

A subscriber delete also removes that subscriber's CDR file in `/tmp/webconsole/`, not the others' (D47).

## New subscribers get a home DID

`webui_service/trust_anchor.go` builds `provision.HomeDIDs` from `trustAnchor.didService` and
`trustAnchor.enrollmentKeyFile` (both required). Each create runs the TA doc's step 2
(`docs/free5gc-ta-tandem-integration.md` in trust-anchor): new home DID at the DID service →
`add_owner` as that DID with the core enrollment key → remove the key → data → phonebook entry
`{ownerId, homeDid}`. Delete: data (empty values) → delete the home DID → tenant record → phonebook. The old one-off
MongoDB migration (`--migrate-mongo-to-ta`) was removed (decisions D41).

## Start-up

`startTrustAnchor` connects in the background and retries every 2 s. Login works at once (MongoDB);
until the TA is connected, every subscriber request answers **503**. Log lines: `[TA] connecting ...`,
`[TA] trust anchor not reachable yet (attempt N)`, `[TA] connected to trust anchor ... as owner 1`.

## What MongoDB still holds

- The webconsole's own data: logins (`userData`, with bcrypt password hashes), tenants (`tenantData`),
  profiles (`profileData`). Not in the TA on purpose: login must work while the TA is down, and these are
  management data of the webconsole, not subscriber data (decisions D37, corrected reasons).
- PCF's per-session copies of charging data (`policyData.ues.chargingData` rows with a `ratingGroup`),
  which CHF reads and updates on every credit request; the charging record page reads them
  (`GetChargingRecord`). See [pcf.md](pcf.md).
- The migration markers (`webconsole.taMigration`) and the old subscriber rows (backup, read by the
  migration only).

## Known limits

- DELETE of one PLMN deletes the whole subscriber in the TA (all PLMNs). Upstream's MongoDB delete also
  removed the PLMN-independent data (authentication, policy, GPSI map), so the subscriber was gone in
  effect there too (D31).
- POST of several subscribers (`/:n`) stops at the first failure; the subscribers before it stay
  (upstream behaviour). With a GPSI, each gets the next MSISDN (D46). The UI does not use
  `/:n`: it sends one POST per subscriber and counts IMSI and MSISDN up itself (`incrementId`).
- `provision` serializes writes per SUPI (and the GPSI index per GPSI) inside one webconsole process
  only. Two webconsoles could still race.
- The form shows the live SQN (UDR advances it in `auth`, not in `webAuth`) and sends it back on save. If the
  UE authenticates between load and save, the SQN goes back; the UE then resynchronises.
- These routes still do not check the login (not subscriber data): single profile GET, PUT and DELETE,
  and `GET /api/ue-pdu-session-info`.
- Changing the quota of a running session ("recharge", `sendRechargeNotification`) is not wired to the
  TA path. Upstream's PUT deleted the session rows before it looked for them, so it did not fire there
  either.
- A tenant user sees only subscribers with a tenant record; subscribers written by other tools are listed for admins only.
- The list, the static IP check and the charging list read every subscriber from the TA: fine for a
  lab, slow for many thousands of subscribers.
