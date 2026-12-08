# What changed in the webconsole (phase 6)

The webconsole creates, changes and deletes subscribers. It now does this in the TA through
`tasdk/provision`. MongoDB stays a second copy (see "Why MongoDB stays").

## Files

| File (in `free5gc/webconsole/backend/`) | What |
|---|---|
| `WebUI/ta_subscriber.go` | Subscriber ↔ TA: build records from the UI data, read them back, map errors to HTTP |
| `WebUI/api_webui.go` | The subscriber handlers call the TA **before** MongoDB, and stop on a TA error |
| `webui_service/trust_anchor.go` | Connect to the TA in the background at start; close at stop |
| `factory/config.go` | `trustAnchor.ownerId` and `trustAnchor.callTimeout` (both optional) |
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

SM policy DNN keys are stored with `.` replaced by `_` (as in MongoDB, as the UDR expects).
The UI gets them back with `.`.

## Request by request

| Request | TA step | On TA error |
|---|---|---|
| `POST /api/subscriber/:ueId/:plmn[/:n]` | `provision.Create` (fails if it exists) | 409 exists, 400 bad data, 503 not connected, 500 other. MongoDB is not written. |
| `PUT /api/subscriber/:ueId/:plmn` | `provision.Put` (creates if missing; removed slices are deleted) | same |
| `PATCH ...` | `provision.Put` (the body is a whole subscriber; the frontend does not use PATCH) | same |
| `DELETE /api/subscriber/:ueId/:plmn` | `provision.Delete` | MongoDB is not changed, so a retry sees the same state |
| `DELETE /api/subscriber` (several) | `provision.Delete` for each | stops at the first error |
| `GET /api/subscriber/:ueId/:plmn` | read from the TA | not in TA or TA error: MongoDB (error is logged) |
| `GET /api/subscriber` | list from the TA (one row per PLMN) | TA error or empty list: MongoDB |

## Start-up

`startTrustAnchor` connects in the background and retries every 2 s. The UI works at once (MongoDB);
until the TA is connected, subscriber changes answer **503**. Log lines: `[TA] connecting ...`,
`[TA] trust anchor not reachable yet (attempt N)`, `[TA] connected to trust anchor ... as owner 1`.

## Why MongoDB stays (for now)

- PCF and CHF read flow rules, QoS flows and charging data from MongoDB directly, not through the UDR.
- Subscribers created before the TA exist only in MongoDB. The UI reads them from there, and a
  PUT copies them into the TA.

## Known limits

- The TA subscriber list does not filter by tenant (as before).
- DELETE of one PLMN deletes the whole subscriber in the TA (all PLMNs), as before.
- The MongoDB checks that run before the TA step (duplicate GPSI, "already exists" for a tenant)
  still use MongoDB data only.
- Upstream: `GET /api/subscriber/:ueId/:plmn` for an unknown subscriber answers 200 with empty data
  (MongoDB fallback without a "not found" check).
