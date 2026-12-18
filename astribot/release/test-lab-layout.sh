#!/usr/bin/env bash
set -euo pipefail
url=https://36.103.180.169/lab-layout.html
curl -fsS --compressed "$url" | cmp "$1" -
curl -fsS -H 'Accept-Encoding: identity' "$url" | cmp "$1" -
curl -fsSI "$url" | grep -iq '^content-type: text/html'
[[ $(curl -sS -o /dev/null -w '%{http_code}' -X POST "$url") == 405 ]]
[[ $(curl -sS -o /dev/null -w '%{http_code}' "$url.gz") == 404 ]]
