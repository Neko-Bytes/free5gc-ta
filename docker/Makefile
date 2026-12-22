# Container lab: the 5G core, the gNB/UE simulator and the TA's operator lab.
# Run from this folder (free5gc/docker). "make" alone lists all commands.
#
#   make up                            start everything (the first build takes a while)
#   (create a subscriber: http://localhost:5000, admin / free5gc)
#   make ue SUPI=imsi-208930000000123  connect a UE with that SUPI
#   make ue-log SUPI=...               did it register?   make ue-stop: stop all UEs
#   make logs S=free5gc-udr            follow one service
#   make down                          stop everything, keep all data
#   make clean                         also delete MongoDB data and our images
#
# No command here deletes the TA's data: that gives the TA a new DID, and then taDid in
# config/*.yaml must be changed. Details: ../docs/ta-integration/container-lab.md

TA_LAB  := ../../trust-anchor/deploy/tandem-lab-operator
TA_CONF := $(TA_LAB)/generated/did-service/config.yaml
# The host ports must be set on every start, or compose falls back to the TA lab's defaults.
TA      := cd $(TA_LAB) && TA_PORT=9446 DID_SERVICE_PORT=8082 docker compose
CORE    := docker compose
IMAGES  := tasdk-lab/udr:dev tasdk-lab/pcf:dev tasdk-lab/webui:dev

# Shown in the start banner of our three images.
export UDR_COMMIT   = $(shell git -C ../NFs/udr rev-parse --short=8 HEAD)
export PCF_COMMIT   = $(shell git -C ../NFs/pcf rev-parse --short=8 HEAD)
export WEBUI_COMMIT = $(shell git -C ../webconsole rev-parse --short=8 HEAD)

.DEFAULT_GOAL := help
.PHONY: help up down restart status logs clean ta-up ta-stop ta-logs ta-check core-up core-down ue ue-log ue-stop need-supi

help: ## list the commands
	@awk -F ':.*## ' '/^[a-z-]+:.*## / {printf "  make %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

##### everything
up: ## start the TA lab, then the core (rebuilds from the working tree)
	@$(MAKE) --no-print-directory ta-up
	@$(MAKE) --no-print-directory ta-check
	@$(MAKE) --no-print-directory core-up

down: ## stop the core, then the TA lab; data is kept
	@$(MAKE) --no-print-directory core-down
	@$(MAKE) --no-print-directory ta-stop

restart: core-down core-up ## recreate the core only (after a code or config change)

status: ## show the containers of both labs
	@$(CORE) ps -a --format 'table {{.Service}}\t{{.Status}}'
	@$(TA) ps -a --format 'table {{.Service}}\t{{.Status}}'

logs: ## follow the core's logs; one service: S=free5gc-udr
	$(CORE) logs -f --tail=100 $(S)

clean: ## remove the core, its MongoDB data and our images (not the TA)
	$(CORE) down -v
	-docker image rm $(IMAGES)

##### the core
core-up: ## start only the core (the TA lab must run)
	$(CORE) up -d --build

core-down: ## stop only the core
	$(CORE) down

##### the TA's operator lab
$(TA_CONF): # first time only: lab CA, NF keys, core DID document
	cd $(TA_LAB) && ./setup.sh udr pcf webconsole

ta-up: $(TA_CONF) ## start only the TA lab
	$(TA) up -d --build

ta-stop: ## stop only the TA lab; data is kept
	$(TA) stop

ta-logs: ## follow the TA's and the DID service's logs
	$(TA) logs -f --tail=100 trust-anchor did-service

ta-check: ## compare the running TA's DID with taDid in config/*.yaml
	@for i in $$(seq 30); do \
	  did=$$( ($(TA) logs --no-log-prefix trust-anchor 2>/dev/null) | grep 'TA DID' | grep -o 'did:key:z[A-Za-z0-9]*' | tail -1); \
	  [ -n "$$did" ] && break; sleep 1; \
	done; \
	[ -n "$$did" ] || { echo "TA DID not found, see: make ta-logs" >&2; exit 1; }; \
	for f in config/udrcfg.yaml config/pcfcfg.yaml config/webuicfg.yaml; do \
	  grep -Eq "taDid: *$$did( |\$$)" $$f || { echo "$$f: taDid must be $$did" >&2; bad=1; }; \
	done; \
	[ -z "$$bad" ] && echo "taDid ok: $$did"

##### UEs (one container, ueransim, runs the gNB and all UEs)
need-supi:
	@echo '$(SUPI)' | grep -Eqx 'imsi-[0-9]{14,15}' || { echo "give the subscriber: SUPI=imsi-<14 or 15 digits>" >&2; exit 1; }

ue: need-supi ## connect a UE: SUPI=imsi-... (use a new SUPI per run)
	@docker exec -d ueransim sh -c './nr-ue -c config/uecfg.yaml -i $(SUPI) > /tmp/$(SUPI).log 2>&1'
	@sleep 5; $(MAKE) --no-print-directory ue-log

ue-log: need-supi ## show the UE's registration and sessions: SUPI=imsi-...
	@docker exec ueransim grep -E 'Registration|PDU Session|TUN' /tmp/$(SUPI).log

ue-stop: ## stop all UEs
	-@docker exec ueransim pkill nr-ue
