# free5GC in Docker, connected to the trust anchor (TA).
# Start the TA first, then run these commands in this folder:
#
#   make up                         build and start free5GC
#   make down                       stop it, data is kept
#   make restart                    stop and start again (after a config change)
#   make status                     show the containers
#   make logs NF=udr                follow the logs of one NF (udr, pcf, amf, webui, ...)
#   make ue IMSI=208930000000123    connect a UE; first create it at http://localhost:5000 (admin / free5gc)
#   make ue-stop                    disconnect all UEs
#   make clean                      stop it and delete its MongoDB data
#
# TA settings (address, taDid): config/udrcfg.yaml, pcfcfg.yaml, webuicfg.yaml
# trust-anchor in another folder: export TA_DIR=/path/to/trust-anchor

.PHONY: help up down restart status logs ue ue-stop clean

help:
	@sed -n 's/^#   //p' Makefile

up:
	docker compose up -d --build

down:
	docker compose down

restart: down up

status:
	docker compose ps -a

logs:
	docker compose logs -f --tail=100 $(NF:%=free5gc-%)

ue:
	@test -n "$(IMSI)" || { echo "usage: make ue IMSI=208930000000123"; exit 1; }
	docker exec -d ueransim sh -c './nr-ue -c config/uecfg.yaml -i imsi-$(IMSI) > /tmp/ue-$(IMSI).log 2>&1'
	@sleep 5
	@docker exec ueransim grep -E 'Registration|PDU Session|TUN' /tmp/ue-$(IMSI).log

ue-stop:
	docker exec ueransim pkill nr-ue

clean:
	docker compose down -v
