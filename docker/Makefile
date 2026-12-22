# Container lab: 5G core + trust anchor (TA) + simulated UEs. Run in free5gc/docker:
#
#   make up                         start everything (also after a code change)
#   make down                       stop everything, data is kept
#   make restart                    down + up (after a config change)
#   make status                     what is running?
#   make logs NF=udr                follow the logs of one NF (udr, pcf, amf, webui, ...)
#   make ta-logs                    follow the logs of the TA
#   make ue IMSI=208930000000123    connect a UE; first create it at http://localhost:5000 (admin / free5gc)
#   make ue-stop                    disconnect all UEs
#   make clean                      delete the core and its MongoDB data (never the TA's data)

TA_DIR := ../../trust-anchor/deploy/tandem-lab-operator
TA     := cd $(TA_DIR) && TA_PORT=9446 DID_SERVICE_PORT=8082 docker compose

.PHONY: help up down restart status logs ta-logs ue ue-stop clean

help:
	@sed -n 's/^#   //p' Makefile

up:
	@test -d $(TA_DIR)/generated || (cd $(TA_DIR) && ./setup.sh udr pcf webconsole)
	$(TA) up -d --build
	docker compose up -d --build

down:
	docker compose down
	$(TA) stop

restart:
	$(MAKE) down
	$(MAKE) up

status:
	@docker compose ps -a --format 'table {{.Name}}\t{{.Status}}'
	@$(TA) ps -a --format 'table {{.Name}}\t{{.Status}}'

logs:
	docker compose logs -f --tail=100 $(NF:%=free5gc-%)

ta-logs:
	$(TA) logs -f --tail=100 trust-anchor did-service

ue:
	@test -n "$(IMSI)" || (echo "usage: make ue IMSI=208930000000123"; exit 1)
	docker exec -d ueransim sh -c './nr-ue -c config/uecfg.yaml -i imsi-$(IMSI) > /tmp/ue-$(IMSI).log 2>&1'
	@sleep 5
	@docker exec ueransim grep -E 'Registration|PDU Session|TUN' /tmp/ue-$(IMSI).log

ue-stop:
	@docker exec ueransim pkill nr-ue && echo "UEs stopped" || echo "no UE is running"

clean:
	docker compose down -v
