FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends tor obfs4proxy ca-certificates \
    && rm -rf /var/lib/apt/lists/* && install -d -o debian-tor -g debian-tor -m 0700 /var/lib/tor
COPY torrc /etc/tor/torrc
COPY run.sh /usr/local/bin/run-tor
USER debian-tor
ENTRYPOINT ["/bin/sh", "/usr/local/bin/run-tor"]
