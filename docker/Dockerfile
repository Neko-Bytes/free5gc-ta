# Images of our UDR, PCF and webui for the container lab (PLAN.md phase 8, decisions D29).
# The upstream image free5gc/<nf>:v4.2.3 stays the base (same layout, tini, certs as free5gc-compose
# runs it); only our binary, and for the webui our frontend, replace the upstream ones.
# Built by docker/compose.yaml: target udr, pcf or webui, main context = the NF's folder, extra context
# "tasdk" = ../tasdk (the go.mod replace lines need it next to the NF, as in the free5gc tree).
# These images contain tasdk/pb (generated from the TA's private proto): never push them to a public registry.

ARG GO_IMAGE=golang:1.26.2-alpine
ARG NODE_IMAGE=node:20-bookworm-slim
ARG UDR_BASE=free5gc/udr:v4.2.3
ARG PCF_BASE=free5gc/pcf:v4.2.3
ARG WEBUI_BASE=free5gc/webui:v4.2.3

# One Go binary. SRC = path of the NF in the free5gc tree, so that ../tasdk or ../../tasdk resolves.
FROM ${GO_IMAGE} AS gobuild
ARG SRC
ARG MAIN
ARG BIN
ARG COMMIT_HASH=dev
WORKDIR /src
COPY --from=tasdk . tasdk/
COPY . ${SRC}/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd "${SRC}" && CGO_ENABLED=0 go build -trimpath \
      -ldflags "-X github.com/free5gc/util/version.VERSION=tasdk-lab -X github.com/free5gc/util/version.COMMIT_HASH=${COMMIT_HASH}" \
      -o "/out/${BIN}" "${MAIN}"

FROM ${NODE_IMAGE} AS frontend
WORKDIR /src
COPY frontend/ ./
RUN corepack enable && yarn install --immutable && yarn build

FROM ${UDR_BASE} AS udr
COPY --from=gobuild /out/udr /free5gc/udr

FROM ${PCF_BASE} AS pcf
COPY --from=gobuild /out/pcf /free5gc/pcf

FROM ${WEBUI_BASE} AS webui
COPY --from=gobuild /out/webui /free5gc/webui
# Our frontend reads subscriber data that may lack fields (webconsole commit c5abd69); not upstream's.
RUN rm -rf /free5gc/public
COPY --from=frontend /src/build /free5gc/public
