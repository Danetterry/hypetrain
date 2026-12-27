#!/bin/sh
# Fail closed if the pinned upstream source changes; don't touch any other code.
set -eu
file="${1:?path to pinned RSS-Bridge lib/http.php}"
old='        curl_setopt($ch, CURLOPT_CONNECTTIMEOUT, 1);'
new='        curl_setopt($ch, CURLOPT_CONNECTTIMEOUT, 12);'
test "$(grep -Fxc "$old" "$file")" = 1
if grep -Fxq "$new" "$file"; then exit 1; fi
sed -i 's/^        curl_setopt(\$ch, CURLOPT_CONNECTTIMEOUT, 1);$/        curl_setopt($ch, CURLOPT_CONNECTTIMEOUT, 12);/' "$file"
test "$(grep -Fxc "$new" "$file")" = 1
if grep -Fxq "$old" "$file"; then exit 1; fi
