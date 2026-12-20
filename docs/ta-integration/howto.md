# How to ...

All paths start in the workspace folder `dfki/`.

## Run the unit tests (no TA needed)

```sh
cd free5gc/tasdk && go vet ./... && go test -race ./...
cd free5gc/NFs/udr && go vet ./... && go test -race ./...
cd free5gc/NFs/pcf && go vet ./... && go test -race ./...
cd free5gc/webconsole && go vet ./... && go test -race ./...
```

- `-race` turns on the race detector (see [go-concepts.md](go-concepts.md), "Data race").
- Add `-v` to see every test name, `-run TestName` to run one test, `-count=1` to skip the test cache.

## Regenerate the gRPC stubs after a proto change

```sh
cd free5gc/tasdk && ./pb/gen.sh && cat pb/SOURCE && go test ./...
```

Needs `protoc`, `protoc-gen-go`, `protoc-gen-go-grpc` in `PATH` (they are in `~/go/bin`).

## Start the trust anchor (Docker): the TA's operator lab

The core runs against the TA's own lab for a core (decisions D41): profile `config/TANDEM-core`
(mTLS only), its Trillian stack and the DID service. README: `trust-anchor/deploy/tandem-lab-operator/`.

```sh
cd trust-anchor/deploy/tandem-lab-operator
./setup.sh udr pcf webconsole        # once: lab CA, one key per NF, core DID document (git-ignored generated/)
TA_PORT=9446 DID_SERVICE_PORT=8082 docker compose up --build -d   # first build takes a while
docker compose logs trust-anchor | grep 'TA DID'   # goes into taDid of every NF config
```

- Ports: TA mTLS `127.0.0.1:9446`, DID service internal API `127.0.0.1:8082`. The defaults (9443, 8080)
  are taken by the old `config/TA` lab (`trust-anchor/docker-compose.yml`), which stays as it is (D38).
- Every NF config has `trustAnchor: {addr, keyFile, did, taDid}` (`config/*.yaml`): its own key from
  `generated/keys/<nf>.pem` and the core's DID `did:web:dids.core.tandem.lab`. The TA lets all NF keys
  act as the core's owner (its log: `Admin owner 1 bound to did:web:dids.core.tandem.lab`).
- A key that is not in the core's DID document: the TA closes the connection after the handshake, the NF
  logs "not reachable yet ... error reading server preface: EOF" and keeps retrying; the TA log says
  "certificate key is not an authentication key of did:web:...".
- A new `taDid` after `docker compose down -v` of the operator lab (the TA key is in its volume).
- If Docker says `permission denied ... docker.sock`: your user is not in the `docker` group.
  Either use `sudo docker compose ...`, or run `sudo usermod -aG docker $USER` once and log in again.
- Stop it: `docker compose down`. **`docker compose down -v` deletes all TA data** (volumes).

## Run the interop tests (needs the TA)

```sh
cd free5gc/tasdk && go test -tags=interop -count=1 -v ./interop/
```

- Needs `TA_DID` (the TA's did:key, `docker compose logs trust-anchor | grep 'TA DID'`) and
  `TA_MTLS_ADDR` (operator lab: `127.0.0.1:9446`); without `TA_DID` the tests are skipped.
- Each run leaves one new owner and one test value in the TA. They cannot be deleted.

## Run UDR on the TA

1. `free5gc/config/udrcfg.yaml` has `dbConnectorType: trust-anchor` (this is the default in this fork;
   `trust-anchor-sdk` means the same). `trustAnchor` needs `addr`, `keyFile`, `did`, `taDid` (the
   operator lab's values are in the file); `callTimeout` and `phonebookCacheTtl` are optional.
2. Build: `cd free5gc && make udr`.
3. Start the core as usual (`./run.sh`), or UDR alone: `./bin/udr -c ./config/udrcfg.yaml`.
4. In the UDR log, look for:
   - `[tasdk] connecting to trust anchor at ...`
   - `[tasdk] trust anchor not reachable yet (attempt N)` while the TA is starting
   - `[tasdk] connected to trust anchor <TA ID>`, then `register to NRF successfully`
   - `[tasdk] phonebook watch: ...` only if the TA's notification stream fails (the cache then
     falls back to its TTL)

UDR alone still needs NRF to register; NRF needs MongoDB (`config/nrfcfg.yaml`).

## Test UDR by hand (without the whole core)

1. Start NRF with a copy of `config/nrfcfg.yaml` that sets `oauth: false` (otherwise every call needs a token).
2. Start UDR (`dbConnectorType: trust-anchor`). Wait for `Server started` in its log.
3. The subscriber must exist in the TA: create it with the webconsole (section below).
4. Call UDR, for example:
   ```sh
   B=http://127.0.0.4:8000/nudr-dr/v2/subscription-data
   curl -i $B/imsi-208930000000001/authentication-data/authentication-subscription   # 200
   curl -i $B/imsi-208930000000099/authentication-data/authentication-subscription   # 404 USER_NOT_FOUND
   ```

## Run the webconsole against the TA

1. `config/webuicfg.yaml`: `trustAnchor` with `addr`, `keyFile`, `did`, `taDid`, `didService`,
   `enrollmentKeyFile` (required); optional `callTimeout`.
2. Build: `cd free5gc && make webconsole`, then start it as usual.
3. In its log: `[TA] connected to trust anchor TANDEM-Operator as owner 1`.
4. Create a subscriber in the UI (or `POST /api/subscriber/...` with the login token in header `Token`).
   Log: `[TA] created a subscriber as owner <N>` (no SUPI in logs); the DID service logs the new home DID.

## MongoDB mode

`dbConnectorType: mongodb` exists in the code, but the MongoDB connect in UDR is commented out in this
fork (`pkg/service/init.go`, `[MONGO REMOVED]`), so it does not work without code changes.
The first TA connector (`internal/database/tadb`) was removed in phase 7.

## Take over a UE's owner (TA doc step 3)

After a subscriber was created in the webconsole (operator lab running):
```sh
cd free5gc/tasdk && go run ./cmd/ue-takeover -supi imsi-208930000000001 \
  -ta-did "$(cd ../../trust-anchor/deploy/tandem-lab-operator && docker compose logs trust-anchor | grep -o 'did:key:z[1-9A-HJ-NP-Za-km-z]*' | head -1)" \
  -core-key ../../trust-anchor/deploy/tandem-lab-operator/generated/keys/webconsole.pem -key-out /path/to/ue.pem
```
Output ends with `takeover done: the UE's own key acts as owner N, the same owner the core created`.
The UE still registers as before (the core keeps its admin link). Keep `ue.pem`: it is the only key of the
UE's owner. Defaults: TA `127.0.0.1:9446`, DID service `http://127.0.0.1:8082`, core DID
`did:web:dids.core.tandem.lab` (all flags: `-h`).

## Run the whole core in Docker (container lab)

UE registration, PDU session and ping with UDR, PCF and webconsole on the TA:
[container-lab.md](container-lab.md).
