#!/bin/sh
# Only the application publishes config.json. Test a private snapshot so a
# concurrent rollback cannot change the bytes between validation and startup.
dir=${XRAY_CONFIG_DIR:-/run/hypetrain}
fallback=${XRAY_FALLBACK:-/etc/xray/config.json}
umask 077
tmp=$(mktemp -d) || exit 1
snapshot=$tmp/config.json
trap 'rm -f "$snapshot"; rmdir "$tmp"' EXIT
pid=
active=
stop() {
    if [ -n "$pid" ]; then
        kill "$pid" 2>/dev/null || :
        wait "$pid" || :
        pid=
    fi
    active=
}
report() {
    if [ "$(cat "$dir/status")" != "$1" ]; then
        printf '%s\n' "$1" > "$dir/status"
    fi
}
trap 'stop; exit 0' INT TERM
while :; do
    [ -w "$dir/status" ] || { sleep 1; continue; }
    file=$dir/config.json
    [ -s "$file" ] || file=$fallback
    if [ ! -s "$file" ]; then
        stop
        rm -f "$snapshot"
        report empty
        sleep 1
        continue
    fi
    sum=$(sha256sum "$file") || { sleep 1; continue; }
    version=${sum%% *}
    if [ "$active" != "$version" ] || ! kill -0 "$pid" 2>/dev/null; then
        cp "$file" "$snapshot" || { sleep 1; continue; }
        sum=$(sha256sum "$snapshot")
        [ "${sum%% *}" = "$version" ] || continue
        if timeout 6 xray run -test -config "$snapshot" >/dev/null 2>&1; then
            stop
            xray run -config "$snapshot" >/dev/null 2>&1 &
            pid=$!
            sleep 1
            if kill -0 "$pid" 2>/dev/null; then
                active=$version
            fi
        fi
    fi
    result=error
    [ "$active" != "$version" ] || result=ok
    report "$version $result"
    sleep 1
done
