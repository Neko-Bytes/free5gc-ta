# Container lab: 5G core + simulated UEs. Start the trust anchor (TA) yourself first. Run in free5gc/docker:
#
#   make up                         start the core (also after a code change)
#   make down                       stop the core, data is kept
#   make restart                    down + up (after a config change)
#   make status                     what is running?
#   make logs NF=udr                follow the logs of one NF (udr, pcf, amf, webui, ...)
#   make ue IMSI=208930000000123    connect a UE; first create it at http://localhost:5000 (admin / free5gc)
#   make ue-stop                    disconnect all UEs
#   make clean                      delete the core and its MongoDB data
#
# Needed on the PC, once:
#   - x86-64 Linux with Docker, and the kernel modules gtp5g and sctp
#   - our NFs:  git submodule update --init NFs/udr NFs/pcf webconsole   (in free5gc/)
#   - the TA's lab trust-anchor/deploy/tandem-lab-operator, set up with: ./setup.sh udr pcf webconsole
# If trust-anchor is not next to free5gc:  export TA_DIR=/path/to/trust-anchor

export TA_DIR ?= ../../trust-anchor
KEYS     := $(TA_DIR)/deploy/tandem-lab-operator/generated/keys
UPSTREAM := ../../free5gc-compose

.PHONY: help up down restart status logs ue ue-stop clean

help:
	@sed -n 's/^#   //p' Makefile

# Every TA has its own DID: take it from the running TA and write it into our three configs.
up: $(UPSTREAM)
	@test -f $(KEYS)/pcf.pem || { echo "no NF keys in $(KEYS): set TA_DIR, or run the TA's setup.sh"; exit 1; }
	@did=$$(docker logs tandem-lab-operator-trust-anchor-1 2>&1 | grep -o 'TA DID did:key:z[A-Za-z0-9]*' | tail -1 | cut -d' ' -f3); \
	test -n "$$did" || { echo "the TA is not running, start it first"; exit 1; }; \
	sed -i "s/taDid: did:key:[A-Za-z0-9]*/taDid: $$did/" config/udrcfg.yaml config/pcfcfg.yaml config/webuicfg.yaml
	docker compose up -d --build

$(UPSTREAM):
	git clone https://github.com/free5gc/free5gc-compose.git $@
	git -C $@ checkout -q 887b9a1

down:
	docker compose down

restart:
	$(MAKE) down
	$(MAKE) up

status:
	@docker compose ps -a --format 'table {{.Name}}\t{{.Status}}'

logs:
	docker compose logs -f --tail=100 $(NF:%=free5gc-%)

ue:
	@test -n "$(IMSI)" || { echo "usage: make ue IMSI=208930000000123"; exit 1; }
	docker exec -d ueransim sh -c './nr-ue -c config/uecfg.yaml -i imsi-$(IMSI) > /tmp/ue-$(IMSI).log 2>&1'
	@sleep 5
	@docker exec ueransim grep -E 'Registration|PDU Session|TUN' /tmp/ue-$(IMSI).log

ue-stop:
	@docker exec ueransim pkill nr-ue && echo "UEs stopped" || echo "no UE is running"

clean:
	docker compose down -v
