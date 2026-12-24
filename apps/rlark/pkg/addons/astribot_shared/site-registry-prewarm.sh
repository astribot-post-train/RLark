# A read that stalls for STALL seconds is dropped and asked for again (up to 5 times). An image counts as warm
# once a pass returns every layer at the first request and at local speed (over LOCAL_MBPS); a layer whose first
# fetch stalled reaches the cache only after that fetch ends, so the pass is repeated until then.
set -eu
login="$(cat /run/site-registry/proxy-username):$(cat /run/site-registry/proxy-password)"
auth="Authorization: Basic $(printf '%s' "$login" | base64 | tr -d '\n')"
accept="Accept: application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json"
accept="$accept,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json"

get() { # url file: prints how many requests it took
  for attempt in 1 2 3 4 5; do
    wget -q -T "$STALL" --header "$auth" --header "$accept" -O "$2" "$1" && { echo "$attempt"; return 0; }
    echo "  retry $attempt: $1" >&2
    sleep $((attempt * 5))
  done
  echo "FAILED: $1" >&2
  return 1
}

# The "digest size" of every blob a manifest file names, a line each. An entry holds the two in either order. What
# the manifest is about (an attestation's "subject") is a manifest, fetched as the index names it, not a blob.
blobs() { # file
  tr -d '\n' < "$1" | sed 's/"subject": *{[^}]*}//g' |
    grep -o '"digest": *"sha256:[0-9a-f]\{64\}"\|"size": *[0-9]*' |
    awk -F '[": ]+' '
      $2 == "digest" { digest = $3 ":" $4 }
      $2 == "size" { size = $3 }
      NR % 2 == 0 { print digest, size }'
}

fetch() { # repo digest: the manifest and every blob below it; prints the blobs retried or slower than local
  get "$URL/v2/$1/manifests/$2" "/tmp/manifest.$2" > /dev/null
  if grep -q '"manifests"' "/tmp/manifest.$2"; then
    for child in $(grep -o 'sha256:[0-9a-f]\{64\}' "/tmp/manifest.$2"); do fetch "$1" "$child"; done
  else
    blobs "/tmp/manifest.$2" | while read -r blob size; do
      local_seconds=$((size / (LOCAL_MBPS * 1048576) + 1))
      start=$(date +%s)
      requests=$(get "$URL/v2/$1/blobs/$blob" /dev/null)
      took=$(($(date +%s) - start))
      if [ "$requests" -gt 1 ] || [ "$took" -gt "$local_seconds" ]; then echo "$blob"; fi
    done
  fi
  rm -f "/tmp/manifest.$2"
}

warm() { # image reference
  path=${1#*/}
  digest=${path##*@}
  repo=${path%@*}
  repo=${repo%:*}
  for pass in 1 2 3 4 5 6 7 8 9 10; do
    began=$(date +%s)
    fetch "$repo" "$digest" > /tmp/slow # not $(fetch): busybox drops -e there, and a failed layer would count as warm
    echo "pass $pass: $1, $(($(date +%s) - began))s, $(wc -l < /tmp/slow) layers slower than local"
    [ -s /tmp/slow ] || return 0
    [ "$pass" = 10 ] || sleep 30
  done
  echo "NOT WARM: $1"
  return 1
}

for ref in $(echo "$PREWARM" | tr ',' ' '); do warm "$ref"; done
echo "prewarm done"
