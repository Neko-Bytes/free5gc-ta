# Container lab: the core, the TA, a gNB and a UE in Docker

PLAN.md phase 8, decisions D29. Status: **built and run end to end on 2026-12-10** (LOG.md): a UE registers,
gets two PDU sessions and pings through the UPF, with UDR, PCF and the webui on the TA.

## What runs where

| Part | Comes from | Network |
|---|---|---|
| 12 NFs, MongoDB, UERANSIM (gNB + UE) | upstream `free5gc-compose` at `887b9a1`, unchanged, images v4.2.3 | `tasdk-lab_privnet` 10.100.200.0/24 (bridge `br-free5gc`) |
| UDR, PCF, webui | our fork: `docker/Dockerfile` (upstream v4.2.3 image + our binary; webui also our frontend) | `privnet` + `trust-anchor_monitoring` |
| Trust anchor | `trust-anchor/docker-compose.yml` (its own project) | `trust-anchor_monitoring` |

MongoDB stays, but holds no provisioned subscriber data any more (PLAN.md phase 10): PCF's per-session
charging rows (read by CHF) and the webui's users, tenants and profiles.

## Files

```
~/dfki/free5gc-compose/          git checkout 887b9a1; never edit it
~/dfki/free5gc/docker/
  compose.yaml                   include the base file + overrides for free5gc-udr, free5gc-pcf, free5gc-webui;
                                 ueransim pinned by digest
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

```
cd ~/dfki/trust-anchor && docker compose up -d          # the TA; creates trust-anchor_monitoring
cd ~/dfki/free5gc/docker
docker compose config --quiet                           # merge check, needs no daemon
UDR_COMMIT=$(git -C ../NFs/udr rev-parse --short=8 HEAD) \
PCF_COMMIT=$(git -C ../NFs/pcf rev-parse --short=8 HEAD) \
WEBUI_COMMIT=$(git -C ../webconsole rev-parse --short=8 HEAD) \
docker compose up -d --build
docker compose logs free5gc-udr | grep -E 'version|tasdk'   # expect our commit, then "[tasdk] connected"
```
`pull_policy: build`: every `up` rebuilds our three images (UDR, PCF, webui) from the working tree (Go
and yarn caches keep it fast). The start banner shows `tasdk-lab` and the commit given in `UDR_COMMIT` /
`PCF_COMMIT` / `WEBUI_COMMIT`. PCF reads flow rules, QoS flows and charging data from the TA
([pcf.md](pcf.md)); CHF stays the upstream image (it reads only PCF's per-session rows in MongoDB).
Subscribers that exist only in an old MongoDB volume: copy them once with the webui binary's
`--migrate-mongo-to-ta` ([webconsole.md](webconsole.md)).

Stop: `docker compose down` in `free5gc/docker` (MongoDB volume kept; add `-v` to drop it). The TA runs in
its own project: `cd ~/dfki/trust-anchor && docker compose stop`. Never `down -v` there: that deletes the
TA's data (decisions D38).

## UE

Use a **new SUPI for each run** (decisions D38): the TA keeps every owner for ever, and its volumes hold
other work, so they are never wiped for the lab. Provision the subscriber in our webui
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
- After DELETE in the webui and 30 s (phonebook cache, D24), a new registration is rejected: UDR answers
  404 to the authentication-subscription query.

## Migration test (old MongoDB subscribers)

Old subscribers in the lab's MongoDB (for example restored from an upstream free5gc-compose run with
`mongodump`/`mongorestore`, collections `subscriptionData.*` and `policyData.*` only) are copied once:
```
docker compose run --rm --no-deps free5gc-webui ./webui -c ./config/webuicfg.yaml --migrate-mongo-to-ta --dry-run
docker compose run --rm --no-deps free5gc-webui ./webui -c ./config/webuicfg.yaml --migrate-mongo-to-ta
```
The log line `[TA migration] ... rows copied: N, in the TA already: N, ...` is the report. A SUPI that is in
the TA already is skipped: rename it in MongoDB first if you want to test a copy.

## Known limits

- The TA's legacy listener has no authentication. It stays on the Docker network and on the host's
  `127.0.0.1` (TA compose default `TA_LEGACY_BIND`); do not publish it further.
- After deleting a subscriber, UDR may still find the old owner for up to 30 s (phonebook cache,
  decisions D24). Wait before testing "deleted subscriber is rejected".
- The TA keeps every owner forever: re-provisioning the same SUPI creates a new owner each time.
- A rejected registration shows cause `CONGESTION` in the UE log: the AMF sends this cause for every
  AUSF error, also for "unknown subscriber" (`NFs/amf/internal/gmm/handler.go:1711-1712`, upstream code).
- `tngf` exits at start (`cannot find interface name`), in the upstream stack too. The lab does not use it.
- `ueransim` is pinned by digest in our `compose.yaml`; `n3iwue` (unused) stays `:latest`; the NF images
  are pinned by tag, not by digest.
- The images contain `tasdk/pb` (generated from the TA's private proto): keep them local, never push them
  to a public registry.
