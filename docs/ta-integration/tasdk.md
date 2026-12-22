# The tasdk module, package by package

Path: `free5gc/tasdk/`. Module: `github.com/Neko-Bytes/free5gc-ta/tasdk`.
Read the packages from the bottom up, in this order.

## pb — generated gRPC code

- **Job:** Go types and client/server code for the TA's gRPC API.
- **Made by:** `tasdk/pb/gen.sh` from `trust-anchor/trust-anchor-client/protos/trust_anchor.proto`.
- **`pb/SOURCE`** records the TA commit and tool versions it was made from.
- **Rule:** never edit `*.pb.go`. When the TA team changes the proto, run `gen.sh`, then the tests.

## taconn — one connection to the TA

- **Job:** connect, identify the caller, give every call a deadline, and turn gRPC errors
  into a few error kinds.
- **Main parts:**
  - `Config{Addr, Auth, CallTimeout}`, `Dial` (one attempt), `DialWithRetry` (keeps trying).
  - `Conn.Read`, `Write`, `ListCategory`, `OwnerID`, `TaID`, `Close`.
  - `Conn.WatchCategory(owner, category, onSubscribed, onWrite)`: one `subscribe_value_updates` stream,
    blocks until it ends (no deadline). `onSubscribed` runs when the TA accepted it (headers);
    `onWrite` gets each written key. Stream closed by the TA = `ErrUnavailable`, `access_lost` = `ErrDenied`.
  - `Auth`: how the caller proves who it is.
    - `MTLSAuth{Key, DID, TADID}` (phase 9): TLS 1.3 to the TA's mTLS listener with a self-signed
      certificate for `DID` (default: the `did:key` of `Key`). `establish` calls `add_owner`, which
      returns the owner bound to that DID. Contract: `trust-anchor/docs/mtls-clients.md`.
    - `MTLSConfig{KeyFile, DID, TADID}`: the identity keys of an NF's `trustAnchor` config section
      (`keyFile`, `did`, `taDid`), embedded inline by UDR, PCF and webconsole. `Auth()` loads and checks it.
    - `LoadKeyFile` reads a PKCS#8 PEM Ed25519 key (`openssl genpkey -algorithm ed25519`).
      `DIDKey` gives a public key's `did:key` (for the TA's `admin-did`).
  - Error kinds: `ErrUnavailable`, `ErrDenied`, `ErrUnauthenticated`, `ErrInvalidArgument`,
    `ErrNotFound`, `ErrInternal`, `ErrInvalidConfig`.
- **Important rules:**
  - A missing key is not an error: `Read` returns empty bytes.
  - `Dial` binds the key to its owner at startup (`add_owner`), so a wrong key or DID fails early.
  - Answers may be up to 64 MiB (`get_category` is one message); keepalive 30 s + 10 s notices a TA host that
    disappears (D46).
  - `DialWithRetry` does not retry `ErrUnauthenticated` or `ErrInvalidConfig`: waiting cannot fix them.
  - After the first `UNAUTHENTICATED` answer a Conn refuses every later call itself, without asking the
    TA (`revoked`). Why: the TA then no longer accepts the key (revoked), and a client must not retry
    with it (`trust-anchor/docs/free5gc-ta-tandem-integration.md`, "Timing"). Restart with a valid key.
    The latch fires only if a call reaches the TA in the 10 s before it closes the revoked connection;
    after that the TA drops new connections at the handshake, which looks like `ErrUnavailable` (D44).
  - The owner check at startup (`establish`, an `add_owner`) keeps the TA's error kind. The TA checks the
    key in the handshake, so `add_owner` fails only with INTERNAL (a server fault: retried) or
    UNAUTHENTICATED (a key revoked on this connection: not retried). A wrong key never gets that far: the
    TA drops the handshake, which looks like `ErrUnavailable` (D44).
  - `MTLSAuth` accepts the TA only if its certificate's single `did:` SAN URI is `TADID` and its key
    is the key in that DID. `TADID` comes from config, never from `get_ta_id` (the answer would come
    over the connection it has to vouch for). No CA and no host name check: the TA's certificate is
    self-signed. A wrong `TADID` fails the handshake: that is `ErrUnavailable`, so `DialWithRetry`
    keeps trying and logs the "expected <DID>" error at each attempt.
  - Over mTLS `add_owner` cannot create subscriber owners: it always returns the caller's own owner
    (`trust-anchor/src/api/rpc.rs` `add_owner`). `provision.Create` needs home DIDs for that (phase 9b).
  - A `Conn` never changes after `Dial`, so it needs no lock.
- **Tests:** `conn_test.go` runs a fake TA server in memory (`bufconn`); `errors_test.go`;
  `mtls_test.go` (real TLS 1.3 over `bufconn`, a fake mTLS TA that binds DIDs to owners);
  `didkey_test.go` (base58 vectors, a did:key vector checked once against the TA's encoder).
  Real TA: `interop/mtls_test.go` (`TA_DID`, `TA_MTLS_ADDR`).

## tastore — JSON records on top of raw bytes

- **Job:** give the TA's bytes a meaning: records, "not found", deletion, safe updates.
- **Main parts:**
  - `Store` with `Get`, `Put` (returns *created*), `Delete` (returns *existed*), `List(prefix)`, `Update`,
    `Clear` (empties every value of a category, also values that are no envelope; for subscriber delete).
  - `Backend` interface below it: the real `*taconn.Conn` or the fake `*MemBackend`.
  - The envelope: `{"tasdk":1,"t":type,"d":data}`. A deleted record is an empty value (D42).
- **Important rules:**
  - `ErrNotFound` for empty bytes only (a missing key or a deleted record).
  - Any other value without an envelope with data is `ErrBadValue`: tasdk is the only writer. The
    pre-tasdk forms (raw JSON, `""`, `{"del":true}` tombstones) were dropped in PLAN.md 9.8.
  - Errors from the TA are passed on, never turned into `ErrNotFound`.
  - `List` never returns the key `"\x00"`: the TA writes it into every category it creates (D43).
  - `List` without a read link fails with `ErrDenied`, like `Get`. Why: the TA's `get_category` answers
    an empty list then, not an error (`trust-anchor/src/state/mod.rs`, `get_category`). So an empty
    answer gets one probe `Read` of `"\x00"`, which the TA refuses without a link (D45). `MemBackend.Unlink`
    models a missing link in tests.
  - `Update` holds a lock for that one key during read-modify-write (`internal/keylock`). Limit: only inside one process.
  - Nothing is written when nothing changes (every TA write stays in the audit log forever):
    `Delete` of a missing record; `Put`/`Update` with data JSON-equal to the stored record of the same
    type (key order does not count).
  - An `UpdateFunc` that returns `nil` data leaves the record as it is (no write, no error).
- **Tests:** `envelope_test.go` (accepted and refused formats), `store_test.go` (50 parallel updates lose nothing; unchanged data is not written).

## schema — where each kind of data lives

- **Job:** one table that maps each UDR collection name to owner kind, category and key.
- **Main parts:** `Lookup(coll)`, `Resource.Key(params)`, `Resource.ListPrefix(params)`, `PhonebookKey(supi)`.
  The table itself is `table.go`.
- **Important rules:**
  - An unknown collection is an error, never a guessed key.
  - Keys that the webconsole writes keep their old names (marked "same"), so existing subscribers
    stay readable. Keys that were wrong before are marked "fixed".
- **Tests:** `TestCoversAllUDRCollections` reads UDR's source code and fails if UDR uses a collection
  the table does not know. This is the alarm when upstream free5gc adds a route.

- **Items (phase 6):** a listable collection can hold several records of one subscriber:
  `ItemKey` gives `smData_20893/1-010203` (one per network slice). `InList(key, prefix)` tells
  whether a key belongs to a list; it does not mix up `smData_20893` and `smData_208930/...`.
- **Webconsole-only collections (phase 6):** `webAuth` (cat 3), `flowRules_<plmn>`, `qosFlows_<plmn>`,
  `chargingDatas_<plmn>` (cat 4). Only the webconsole UI reads them back.

## directory — the phonebook

- **Job:** map a subscriber (SUPI) to its TA owner.
- **Main parts:** `Lookup`, `Register` (fails with `ErrExists` if present), `Remove`, `Forget`, `List`.
  Stored value: `{"ownerId":7,"homeDid":"did:web:...:ue:<id>"}`.
  GPSI index (`gpsi.go`, decisions D34): `LookupGPSI`, `RegisterGPSI` (fails with `ErrGPSITaken` if
  another SUPI has it; same SUPI writes nothing), `RemoveGPSI` (only its own entry), `RemoveOtherGPSIs`
  (all entries of a SUPI except one; lists the category), `CheckGPSI`.
  Key `gpsi-map/<GPSI>` → `{"supi"}`, no cache. `List` does not include GPSI entries.
- **Important rules:**
  - UDR calls `Lookup`, and `LookupGPSI` for identity data. Creating and removing subscribers is the
    webconsole's job.
  - Cache in RAM for 30 s (configurable). Why a limit: the webconsole runs in another process and
    may re-create a subscriber with a new owner.
  - `Watch` / `StartWatch` (UDR and PCF run it after connect): follows the phonebook category in the TA
    (`Conn.WatchCategory`) and forgets each written SUPI at once (D24). The whole cache is dropped when a
    stream starts and when it ends (writes may be missed in between); a new stream after the retry
    interval. Stops for good only on `ErrUnauthenticated`, `ErrInvalidArgument`, `ErrInvalidConfig`;
    then the TTL is the only guard. The TTL stays anyway: the TA delivers on a best-effort basis.
  - `Remove` deletes first and forgets the cache entry after. A `Lookup` that was reading from the TA
    during a `Forget` does not cache its answer (counter `gen`), so a removed entry cannot come back.
  - Error texts never contain the SUPI: the phonebook key `ue-map/<SUPI>` that tastore and taconn
    print is replaced with `<supi>` (`redact`); `errors.Is` still works.
- **Tests:** `directory_test.go` (cache expiry with a fake clock, bad entries, parallel lookups,
  Remove during a Lookup, no SUPI in errors).

## provision — add, replace, delete whole subscribers

- **Job:** everything the webconsole does with subscribers. It is the only code that creates owners.
- **Owners** (`homedid.go`): `Owners{NewOwner, Retire}`. The real one, `HomeDIDs`, follows the TA doc
  (`trust-anchor/docs/free5gc-ta-tandem-integration.md`, step 2): `didservice.Create` → `add_owner` as the
  home DID with the core enrollment key (own short connection, retried up to 15 s like the TA's
  `e2e.sh`) → `RemoveKey(core-enrollment)`. On a failure after the create it deletes the home DID
  again. `Retire` deletes the home DID (an unknown one is not an error, so a delete can be retried).
- **Main parts:**
  - `Create(supi, Data)`: fails with `ErrExists` if the SUPI is in the phonebook.
  - `Put(supi, Data)`: replaces the named records and item sets; creates the subscriber if missing.
  - `Delete(supi)`: clears categories 3 and 4 of the owner (`tastore.Clear`: every value, also ones tasdk
    did not write; empty values, D42; a category without link is skipped, D45), retires the home DID,
    empties the tenant record (kept until here, so a failed delete stays visible to the tenant; D47),
    then removes the phonebook entry. A second `Delete` finishes one that failed.
  - `Lookup`, `List`, and on a `Subscriber`: `Get(coll, params)`, `Items(coll, params)`.
  - `Data` = `Records` (one value each) + `Sets` (all items of a list, e.g. all slices).
- **Important rules:**
  - Order: Create = owner (home DID) → data → phonebook **last**. Delete = data → home DID → tenant record → phonebook **last**.
  - Errors from `HomeDIDs` show a home DID as `did:...:ue:<id>`: it names one subscriber, and the
    webconsole logs these errors (`internal/redact`, shared with `directory`'s SUPI and GPSI redaction; D45).
  - A Create that fails after the new owner removes the GPSI entry it wrote and retires the home DID,
    also when ctx was cancelled (D45). The owner and any data already written stay in the TA (no delete).
    If only the answer to the last write (phonebook) was lost, Create asks the TA: entry there = success,
    no answer = nothing is undone, because the subscriber may be live (D46).
  - All input is checked **before** a new owner (an owner can never be deleted again), the SUPI too
    (not empty, no surrounding spaces, at most 256 bytes, no GPSI).
  - `Create`, `Put` and `Delete` of the same SUPI take turns (`internal/keylock`). Without that, two
    creates at the same time each added an owner, and the loser's owner kept the keys for ever.
    Limit: one process only (one webconsole).
  - Error texts carry the owner ID, never the SUPI.
  - `Data.GPSI` (nil = keep): the identity record and the GPSI index change together. A new GPSI is
    claimed before any data write; an old one is released after the new data is written; Delete
    releases it first. Both find the entries in the index by SUPI, not in the identity record (D46).
  - `Patch(supi, Data, merge)`: merges each record into the stored one with the caller's merge function
    (the webconsole passes RFC 7396 `jsonpatch.MergePatch`), under the same per-SUPI lock as `Put`.
    tasdk itself has no JSON-patch dependency.
  - After a new owner, writes refused with `ErrDenied` are retried up to 5 s (admin link not ready).
  - `Put` with an `ItemSet` deletes the other items of that list (a removed slice disappears).
    Records that `Put` does not name stay (e.g. what the UDR wrote at runtime).
  - Only subscriber data: core data (shared data, application data) is refused.
- **Tests:** `homedid_test.go` (call order against a fake DID service, retry, clean-up),
  `provision_test.go` (write order, duplicate, admin-link wait, bad data, item replace,
  delete order, 20 parallel creates/puts of one SUPI add one owner, invalid SUPI, no SUPI in errors).

## didservice — the TA's DID service

- **Job:** the three calls of the DID service's internal API the core needs
  (`trust-anchor/docs/did-service.md`): `Create` (POST `/internal/ue`), `RemoveKey` (POST
  `/internal/ue/{id}/keys`), `Delete` (DELETE `/internal/ue/{id}`).
- **Important rules:** plain HTTP, no authentication (the internal network protects it); every call has a
  timeout (default 5 s) and reads at most 64 KiB; the home DID's ID must be 32 lowercase hex characters
  before it goes into a path. Errors: `ErrNotFound` (404), `ErrRefused` (400), `ErrUnavailable` (no
  answer, 5xx), `ErrBadAnswer`.
  `AddKey` (POST `.../keys` with `{"add": "z6Mk..."}`, the key becomes `#ue`) is for the UE takeover.
- **Tests:** `didservice_test.go` (`httptest` server with the documented answers).

## policydata — PCF's lists in MongoDB shape

- **Job:** read a subscriber's flow rules, QoS flows and charging data (stored by the webconsole per
  PLMN) and return them as the documents PCF read from MongoDB (decisions D36).
- **Main parts:** `Reader.Read(kind, supi)` (all PLMNs, sorted; unknown subscriber = no documents),
  `Docs` (one stored list → documents), `Match` (field filter, case ignored like collation strength 2).
- **Important rules:**
  - The document shape is a contract: PCF copies a charging document to MongoDB for each session, and
    CHF reads `quota`, `unitCost`, `chargingMethod` from that copy. Charging rules copied from the
    webconsole's old MongoDB writes: offline → `quota` "0"; dnn or filter empty → both "" (slice level).
  - Numbers are float64, as mongoapi returned them (`smpolicy.go` asserts `.(float64)`).
- **Users:** PCF (`internal/tadata`), webconsole charging page (`TaChargingDocs`).
- **Tests:** `policydata_test.go`.

## interop — tests against a real TA

- **Job:** check the mTLS contract of the real TA (`trust-anchor/docs/mtls-clients.md`): the same key
  gives the same owner, a wrong `TADID` is refused (`mtls_test.go`, 2 tests). The legacy-listener
  tests were removed in PLAN.md 9.8; the end-to-end proof is the container lab.
- Run only with `go test -tags=interop ./interop/` and a running TA (see [howto.md](howto.md)).
- Each run binds one fresh key to a new owner and writes one value into its category `0x7f`.

## cmd/ue-takeover — the UE's side of the TA doc's step 3 (lab tool)

- **Job:** UERANSIM has no DIDs, so this tool plays the UE for one subscriber: reads its home DID from the
  phonebook (with an NF key of the core), creates a UE key (saved as PKCS#8 PEM, 0600), adds it to the home
  DID (`#ue`), calls `add_owner` as the home DID with it (retried once a second up to T + 10 s), and checks
  that the owner is the one the core created. Prints no SUPI.
- Run: [howto.md](howto.md), "Take over a UE's owner".
