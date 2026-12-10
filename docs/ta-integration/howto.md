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

## Start the trust anchor (Docker)

```sh
cd trust-anchor && docker compose up -d --build     # first build takes a while
docker compose ps                                    # trust-anchor should be "running"
```

- The legacy (plaintext) listener is then on `127.0.0.1:9000`, the TA web UI on `http://127.0.0.1:9200`.
- If Docker says `permission denied ... docker.sock`: your user is not in the `docker` group.
  Either use `sudo docker compose ...`, or run `sudo usermod -aG docker $USER` once and log in again.
- Stop it: `docker compose down`. **`docker compose down -v` deletes all TA data** (volumes).

## Run the interop tests (needs the TA)

```sh
cd free5gc/tasdk && go test -tags=interop -count=1 -v ./interop/
```

- Optional: `TA_ADDR=host:port` and `TA_ADMIN_OWNER=1`.
- Each run leaves one new owner and a few test values in the TA. They cannot be deleted.

## Run UDR on the TA

1. `free5gc/config/udrcfg.yaml` has `dbConnectorType: trust-anchor` (this is the default in this fork;
   `trust-anchor-sdk` means the same). Keep `trustAnchor.addr`; the other `trustAnchor` lines are optional.
2. Build: `cd free5gc && make udr`.
3. Start the core as usual (`./run.sh`), or UDR alone: `./bin/udr -c ./config/udrcfg.yaml`.
4. In the UDR log, look for:
   - `[tasdk] connecting to trust anchor at ...`
   - `[tasdk] trust anchor not reachable yet (attempt N)` while the TA is starting
   - `[tasdk] connected to trust anchor <TA ID>`, then `register to NRF successfully`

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

1. `config/webuicfg.yaml`: `trustAnchor.addr` (default `127.0.0.1:9000`); optional `ownerId`, `callTimeout`.
2. Build: `cd free5gc && make webconsole`, then start it as usual.
3. In its log: `[TA] connected to trust anchor ... as owner 1`.
4. Create a subscriber in the UI (or `POST /api/subscriber/...` with the login token in header `Token`).
   Log: `[TA] created subscriber <SUPI> as owner <N>`.

## MongoDB mode

`dbConnectorType: mongodb` exists in the code, but the MongoDB connect in UDR is commented out in this
fork (`pkg/service/init.go`, `[MONGO REMOVED]`), so it does not work without code changes.
The first TA connector (`internal/database/tadb`) was removed in phase 7.

## Run the whole core in Docker (container lab)

UE registration, PDU session and ping with UDR, PCF and webconsole on the TA:
[container-lab.md](container-lab.md).
