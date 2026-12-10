# Container lab: the core, the TA, a gNB and a UE in Docker

PLAN.md phase 8, decisions D29. Status: files written, **not built or run yet** (see PLAN.md 8a-8e).

## What runs where

| Part | Comes from | Network |
|---|---|---|
| 12 NFs, MongoDB, UERANSIM (gNB + UE) | upstream `free5gc-compose` at `887b9a1`, unchanged, images v4.2.3 | `tasdk-lab_privnet` 10.100.200.0/24 (bridge `br-free5gc`) |
| UDR, webui | our fork: `docker/Dockerfile` (upstream v4.2.3 image + our binary; webui also our frontend) | `privnet` + `trust-anchor_monitoring` |
| Trust anchor | `trust-anchor/docker-compose.yml` (its own project) | `trust-anchor_monitoring` |

MongoDB stays, but holds no provisioned subscriber data any more (PLAN.md phase 10): PCF's per-session
charging rows (read by CHF) and the webui's users, tenants and profiles.

## Files

```
~/dfki/free5gc-compose/          git checkout 887b9a1; never edit it
~/dfki/free5gc/docker/
  compose.yaml                   include the base file + overrides for free5gc-udr, free5gc-webui
  Dockerfile                     targets udr and webui
  Dockerfile.dockerignore        keeps node_modules, bin, public out of the build context
  config/udrcfg.yaml             free5gc-compose's file + [TA LAB] lines
  config/webuicfg.yaml           free5gc-compose's file + [TA LAB] lines
```

How the override works: `include` loads the base file, and its relative paths stay relative to its own
folder. A service named in our file merges into the base service of the same name: `image`, `build` are
replaced, a volume with the same container path replaces the base mount, networks are added. Do not use
`docker compose -f base -f ours`: then every relative path resolves from the base folder, and our config
mounts silently point to free5gc-compose's own files.

## Host requirements

- Docker without sudo: `sudo usermod -aG docker $USER`, then log in again.
- Kernel modules `sctp` (N2) and `gtp5g` (UPF), built for the running kernel. The UPF container uses the
  host's gtp5g.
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

## UE

Provision the subscriber in our webui (`http://localhost:5000`) with the values of free5gc-compose
`config/uecfg.yaml` (SUPI `imsi-208930000000001`, key, OPc, slice). Then:
```
docker exec -it ueransim ./nr-ue -c config/uecfg.yaml
docker exec -it ueransim ping -I uesimtun0 -c 3 8.8.8.8
```
(`ueransim` runs the gNB; the UE runs in the same container. A separate UE container is an option of
free5gc-compose's README.)

## Known limits

- The TA's legacy listener has no authentication. It stays on the Docker network and on the host's
  `127.0.0.1` (TA compose default `TA_LEGACY_BIND`); do not publish it further.
- After deleting a subscriber, UDR may still find the old owner for up to 30 s (phonebook cache,
  decisions D24). Wait before testing "deleted subscriber is rejected".
- The TA keeps every owner forever: re-provisioning the same SUPI creates a new owner each time.
- `ueransim` and `n3iwue` images are `:latest` in free5gc-compose; the NF images are pinned by tag, not by
  digest.
- The images contain `tasdk/pb` (generated from the TA's private proto): keep them local, never push them
  to a public registry.
