# Architecture

## 1. The layers

```
 UDM, PCF, AMF ...          (other free5gc functions, unchanged)
      │  HTTP (Nudr API, TS 29.504)
      ▼
 UDR handlers               NFs/udr/internal/sbi/processor/*.go   (unchanged upstream code)
      │  DbConnector interface: GetDataFromDB(collection, filter), PutDataToDB(...), ...
      ▼
 tasdkdb.Connector          NFs/udr/internal/database/tasdkdb      (translates Mongo terms)
      │
      ▼  ─────────────── tasdk module (shared) ───────────────
 provision   whole subscribers: create, replace, delete (webconsole only)
 schema      where does a collection live?  (owner kind, category, key)
 directory   which TA owner belongs to subscriber X?  (the phonebook)
 tastore     JSON records, "not found", delete, safe read-modify-write
 taconn      one gRPC connection: identity, timeouts, error kinds
 pb          generated gRPC code
      │  gRPC
      ▼
 trust anchor (Rust, separate repo)
```

Each layer only calls the layer below it. No tasdk package knows UDR.
That is why the webconsole (and later other functions) can use tasdk too.

## 2. How data is stored in the TA

The TA stores values under three coordinates:

| Coordinate | Meaning | Example |
|---|---|---|
| owner | whose data it is. Each subscriber has its own owner. The core has owner 1. | 7 |
| category | a group of keys inside the owner (1 byte). Access rights are per category. | `0x03` subscription data |
| key | the name of one value | `auth`, `amData_20893` |

Categories used: `0x01` influence data, `0x02` PFDs, `0x03` subscription data,
`0x04` policy data, `0x10` phonebook. `0x00` is reserved by the TA.
The full list of keys is in `tasdk/schema/table.go`.

The **phonebook** (core owner, category `0x10`, key `ue-map/<SUPI>`) says which owner
belongs to which subscriber.

Every value is stored in an **envelope**: `{"tasdk":1,"t":"authSubs","d":{...record...}}`.
A deleted value is `{"tasdk":1,"del":true}`, because the TA cannot delete.
Values written by the older code (no envelope) are still readable.

## 3. One request, step by step

UDM asks UDR for the authentication data of subscriber `imsi-208930000000001`.

1. UDM → UDR: `GET /nudr-dr/v2/subscription-data/imsi-208930000000001/authentication-data/authentication-subscription`.
2. The UDR handler calls `GetDataFromDB("subscriptionData.authenticationData.authenticationSubscription", {"ueId": "imsi-2089..."})`.
3. `tasdkdb.Connector.resolve`:
   - `schema.Lookup` → owner kind *subscriber*, category `0x03`, key `auth`.
   - `directory.Lookup("imsi-2089...")` → owner 7 (from the RAM cache, or one TA read of the phonebook).
4. `tastore.Store.Get(owner 7, cat 0x03, key "auth")` → `taconn.Conn.Read` → gRPC `read` to the TA.
5. `tastore` unwraps the envelope and returns the JSON record.
6. The connector turns it into a Go map. The handler sends it to UDM as JSON.

## 4. What goes wrong, and what the caller sees

| What happened | Error inside tasdk | UDR answers |
|---|---|---|
| subscriber not in the phonebook | `tasdkdb.ErrUserNotFound` | 404 `USER_NOT_FOUND` |
| key missing or deleted | `tastore.ErrNotFound` | 404 `DATA_NOT_FOUND` |
| TA down, too slow | `taconn.ErrUnavailable` | 500 `SYSTEM_FAILURE` |
| no access right | `taconn.ErrDenied` | 500 `SYSTEM_FAILURE` |
| collection not in the schema | `schema.ErrUnknownCollection` | 500 `SYSTEM_FAILURE` |

Rule: a TA problem is never reported as "not found". Otherwise a TA outage would look
like "this subscriber has no data".

## 5. Who writes what

| Who | Does |
|---|---|
| webconsole | creates and deletes subscribers through `tasdk/provision` (owner + data + phonebook entry) |
| UDR | reads and updates data of existing subscribers. Never creates owners. |
| UDM, PCF, ... | only talk to UDR over HTTP |
