#!/bin/sh
# The app atomically replaces this file. No config means no Tor traffic.
config=/run/hypetrain/bridges.conf
pid=
stop() {
    if [ -n "$pid" ]; then
        kill "$pid" 2>/dev/null || :
        wait "$pid" || :
        pid=
    fi
}
trap 'stop; exit 0' INT TERM
while :; do
    if [ -s "$config" ]; then
        version=$(sha256sum "$config") || continue
        tor -f /etc/tor/torrc &
        pid=$!
        while kill -0 "$pid" 2>/dev/null && [ "$(sha256sum "$config" 2>/dev/null)" = "$version" ]; do
            sleep 1
        done
        stop
    fi
    sleep 2
done
