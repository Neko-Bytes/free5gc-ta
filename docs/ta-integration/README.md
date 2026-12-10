# Trust-anchor integration: start here

This folder explains how free5gc stores subscriber data in the trust anchor (TA)
instead of MongoDB. It is written for learning: short sentences, one idea at a time.

## The idea in three sentences

1. UDR is the free5gc function that stores subscriber data. Other functions (UDM, AUSF, ...) ask UDR.
   PCF is the exception: it reads its flow rules, QoS flows and charging data directly ([pcf.md](pcf.md)).
2. In this fork, UDR stores that data in the trust anchor, a database that logs every change
   and decides who may read what.
3. All code that talks to the TA lives in one Go module, `tasdk`, so UDR, the webconsole
   and later other functions share one correct implementation.

## Files in this folder

| File | Read it when you want to know ... |
|---|---|
| [architecture.md](architecture.md) | how the pieces fit together, and what happens during one request |
| [go-concepts.md](go-concepts.md) | a Go or backend word you do not know (interface, context, mutex, ...) |
| [tasdk.md](tasdk.md) | what each tasdk package does and why |
| [udr.md](udr.md) | what changed inside UDR |
| [webconsole.md](webconsole.md) | what changed inside the webconsole (creating and deleting subscribers; migration from MongoDB) |
| [pcf.md](pcf.md) | what changed inside PCF (flow rules, QoS flows, charging data from the TA) |
| [howto.md](howto.md) | how to run the tests, start the TA, switch UDR to tasdk |
| [decisions.md](decisions.md) | why something was built this way and not another way |
| [PLAN.md](PLAN.md) | the phases, what is done and what is next |
| [container-lab.md](container-lab.md) | core + TA + gNB/UE in Docker (phase 8) |
| [LOG.md](LOG.md) | a diary: what was done when, what was tested, what went wrong |

## Reading order for a beginner

1. This file, then [architecture.md](architecture.md).
2. [go-concepts.md](go-concepts.md): skim it, come back when a word is unclear.
3. [tasdk.md](tasdk.md) together with the code, bottom layer first:
   `tasdk/taconn` → `tasdk/tastore` → `tasdk/schema` → `tasdk/directory`.
4. [udr.md](udr.md) together with `NFs/udr/internal/database/tasdkdb/connector.go`.
5. [webconsole.md](webconsole.md) together with `webconsole/backend/WebUI/ta_subscriber.go`.
6. Run the tests yourself ([howto.md](howto.md)) and read one test per package.

## Where the code is

| Path (from `free5gc/`) | What |
|---|---|
| `tasdk/` | the shared module (own `go.mod`) |
| `tasdk/pb/` | generated gRPC code. Never edit by hand; run `tasdk/pb/gen.sh` |
| `NFs/udr/internal/database/tasdkdb/` | UDR's connector that uses tasdk |
| `NFs/udr/pkg/factory/config.go`, `NFs/udr/pkg/service/init.go` | UDR config and startup changes |
| `webconsole/backend/WebUI/ta_subscriber.go` | webconsole ↔ TA (uses `tasdk/provision`) |
| `NFs/pcf/internal/tadata/` | PCF ↔ TA (uses `tasdk/policydata`) |

Branch: `feature/ta-sdk` in `free5gc`, `NFs/udr`, `NFs/pcf` and `webconsole`.

## Rule for keeping this folder useful

After each piece of work: add an entry to [LOG.md](LOG.md), tick the box in [PLAN.md](PLAN.md),
and update the page of the package you changed. If a page and the code disagree, the code wins:
fix the page.
