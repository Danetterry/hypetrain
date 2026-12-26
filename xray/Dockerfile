FROM ghcr.io/xtls/xray-core:26.11.9 AS core
FROM alpine:3.23
RUN apk add --no-cache ca-certificates
COPY --from=core /usr/local/bin/xray /usr/local/bin/xray
COPY --from=core /usr/local/share/xray /usr/local/share/xray
COPY run.sh /usr/local/bin/run-xray
ENTRYPOINT ["/bin/sh", "/usr/local/bin/run-xray"]
