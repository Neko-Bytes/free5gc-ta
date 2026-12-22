# Container lab: the core, the TA, a gNB and a UE in Docker

PLAN.md phases 8 and 9.7, decisions D29 and D41. First run end to end on 2026-12-10 against the old
`config/TA` TA (legacy listener); since 2026-12-20 against the TA's own operator lab
(`trust-anchor/deploy/tandem-lab-operator`, profile `config/TANDEM-core`): mTLS, one key per NF,
home DIDs (LOG.md).

## What runs where

| Part | Comes from | Network |
|---|---|---|
| 12 NFs, MongoDB, UERANSIM (gNB + UE) | upstream `free5gc-compose` at `887b9a1`, unchanged, images v4.2.3 | `tasdk-lab_privnet` 10.100.200.0/24 (bridge `br-free5gc`) |
| UDR, PCF, webui | our fork: `docker/Dockerfile` (upstream v4.2.3 image + our binary; webui also our frontend) | `privnet` + `tandem-lab-operator_core` |
| Trust anchor, its DID service, Trillian | `trust-anchor/deploy/tandem-lab-operator` (the TA team's lab, its own project) | `tandem-lab-operator_core` |

MongoDB stays, but holds no provisioned subscriber data any more (PLAN.md phase 10): PCF's per-session
charging rows (read by CHF) and the webui's users, tenants and profiles.

## Files

```
~/dfki/free5gc-compose/          git checkout 887b9a1; never edit it
~/dfki/free5gc/docker/
  compose.yaml                   include the base file + overrides for free5gc-udr, free5gc-pcf, free5gc-webui;
                                 ueransim pinned by digest
  Makefile                       shortcuts for the commands below; "make" lists them
  Dockerfile                     targets udr, pcf and webui
  Dockerfile.dockerignore        keeps node_modules, bin, public out of the build context
  config/udrcfg.yaml             free5gc-compose's file + [TA LAB] lines
  config/webuicfg.yaml           free5gc-compose's file + [TA LAB] lines
  config/pcfcfg.yaml             free5gc-compose's file + [TA LAB] lines
```

How the override works: `include` loads the base file, and its relative paths stay relative to its own
folder. A service named in our file merges into the base service of the same name: `image`, `build` are
replaced, a volume with the same container path replaces the base mount, networks are added. Do not use
`docker compose -f base -f ours`: then every relative path resolves from the base folder, and our config
mounts silently point to free5gc-compose's own files.

## Host requirements

- Docker without sudo: `sudo usermod -aG docker $USER`, then log in again.
- Kernel modules `sctp` (N2) and `gtp5g` (UPF), built for the running kernel. The UPF container uses the
  host's gtp5g. free5gc-compose's README asks for gtp5g 0.9.5; **0.9.16 works** with the v4.2.3 UPF
  (ping through the UPF, 2026-12-10).
- Only one free5gc stack at a time: the upstream stack and this one both create the bridge `br-free5gc`
  with 10.100.200.0/24. Run `docker compose down` in one before `up` in the other.

## Start

Short way: start the TA's operator lab (first three commands below), then run `make up` in `free5gc/docker`.
Plain `make` lists all commands and what a new PC needs. The Makefile handles only the core. It clones
free5gc-compose if it is missing and writes the running TA's DID into `taDid` of our three configs. If
trust-anchor is not next to free5gc: `export TA_DIR=/path/to/trust-anchor`. With `make` the start banner
shows `dev` instead of a commit. The same by hand:

```
cd ~/dfki/trust-anchor/deploy/tandem-lab-operator
./setup.sh udr pcf webconsole                           # once: lab CA, NF keys, core DID document
TA_PORT=9446 DID_SERVICE_PORT=8082 docker compose up --build -d   # creates tandem-lab-operator_core
docker compose logs trust-anchor | grep 'TA DID'        # must match taDid in docker/config/*.yaml
cd ~/dfki/free5gc/docker
docker compose config --quiet                           # merge check, needs no daemon
UDR_COMMIT=$(git -C ../NFs/udr rev-parse --short=8 HEAD) \
PCF_COMMIT=$(git -C ../NFs/pcf rev-parse --short=8 HEAD) \
WEBUI_COMMIT=$(git -C ../webconsole rev-parse --short=8 HEAD) \
docker compose up -d --build
docker compose logs free5gc-udr | grep -E 'version|tasdk'   # expect our commit, then "[tasdk] connected"
```
The keys come from the operator lab's `generated/keys/` (git-ignored), mounted read-only, one per NF:
`udr.pem`, `pcf.pem`, `webconsole.pem`, and for the webui also `core-enrollment.pem`. All three present
the core's DID `did:web:dids.core.tandem.lab` and act as the core's owner. The webui reaches the DID
service as `did-service:8080`.
`pull_policy: build`: every `up` rebuilds our three images (UDR, PCF, webui) from the working tree (Go
and yarn caches keep it fast). The start banner shows `tasdk-lab` and the commit given in `UDR_COMMIT` /
`PCF_COMMIT` / `WEBUI_COMMIT`. PCF reads flow rules, QoS flows and charging data from the TA
([pcf.md](pcf.md)); CHF stays the upstream image (it reads only PCF's per-session rows in MongoDB).

Stop: `docker compose down` in `free5gc/docker` (MongoDB volume kept; add `-v` to drop it). The TA runs in
its own project: `cd ~/dfki/trust-anchor/deploy/tandem-lab-operator && docker compose stop`. `down -v` there
deletes the TA's data and its key: the TA gets a new `taDid`, and every NF config must be changed.
The old `config/TA` lab (`~/dfki/trust-anchor`) is no longer used by the core; never `down -v` it (D38).

## UE

Use a **new SUPI for each run** (decisions D38): the TA keeps every owner for ever. Each subscriber
created in the webui gets a home DID at the DID service (`did-service` log: `[DID-SERVICE] created ...`). Provision the subscriber in our webui
(`http://localhost:5000`, admin / free5gc) with the key and OPc of free5gc-compose `config/uecfg.yaml`
(the UI's defaults are the same values), but your own SUPI. Then start the UE with that SUPI:
```
docker exec -d ueransim sh -c './nr-ue -c config/uecfg.yaml -i imsi-2089300XXXXXXXX > /tmp/ue.log 2>&1'
docker exec ueransim grep -E 'Registration|PDU Session|TUN' /tmp/ue.log
docker exec ueransim ping -I uesimtun0 -c 3 8.8.8.8
docker exec ueransim pkill nr-ue                         # stop the UE
```
(`ueransim` runs the gNB; the UE runs in the same container. `-i` overrides the SUPI of `uecfg.yaml`.)

Checks that prove the TA path (done 2026-12-10):
- `docker compose logs free5gc-udr | grep tasdk`: our commit in the banner, `[tasdk] connected` before NRF.
  Same for `free5gc-pcf` and `free5gc-webui` (`[TA] connected`).
- A subscriber created in our webui has **no** document in MongoDB, yet PCF writes per-session charging
  rows for it (`policyData.ues.chargingData` with `ratingGroup`): their quota and method come from the TA.
- After DELETE in the webui, a new registration is rejected at once (UDR's phonebook watch, D24): UDR
  answers 404 to the authentication-subscription query. The DID service logs `deleted <home DID>`.

## Known limits

- The DID service's internal API has no authentication: only the operator lab's network and the host's
  `127.0.0.1` reach it (TA doc). The private keys in `generated/keys/` are lab keys.
- A key that is not in the core's DID document: the NF keeps retrying with "server preface: EOF" or
  "connection reset"; the TA log names the reason (`certificate key is not an authentication key`).
- Revoking an NF key (tested 2026-12-20 with `#udr`, D44): the UE is rejected (`CONGESTION`) within
  1-2 s. If UDR called the TA in the 10 s grace time, it logs `unauthenticated ... no longer an
  authentication key` and then `the TA refused this key earlier`: restart it after the key is back. If not,
  it logs only `trust anchor unavailable` and recovers by itself within seconds of the key coming back.
- UDR and PCF forget a deleted subscriber at once through the TA's notifications. If that stream is down
  (log `[tasdk] phonebook watch: ...`), they may still use the old owner for up to 30 s (D24).
- The TA keeps every owner forever: re-provisioning the same SUPI creates a new owner each time.
- A rejected registration shows cause `CONGESTION` in the UE log: the AMF sends this cause for every
  AUSF error, also for "unknown subscriber" (`NFs/amf/internal/gmm/handler.go:1711-1712`, upstream code).
- `tngf` exits at start (`cannot find interface name`), in the upstream stack too. The lab does not use it.
- `ueransim` is pinned by digest in our `compose.yaml`; `n3iwue` (unused) stays `:latest`; the NF images
  are pinned by tag, not by digest.
- The images contain `tasdk/pb` (generated from the TA's private proto): keep them local, never push them
  to a public registry.
