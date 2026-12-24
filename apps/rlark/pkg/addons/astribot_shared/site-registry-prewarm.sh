# A read that stalls for STALL seconds is dropped and asked for again (up to 5 times). An image counts as warm
# once a pass returns every layer at the first request and at local speed (over LOCAL_MBPS); a layer whose first
# fetch stalled reaches the cache only after that fetch ends, so the pass is repeated until then.
set -eu
login="$(cat /run/site-registry/proxy-username):$(cat /run/site-registry/proxy-password)"
auth="Authorization: Basic $(printf '%s' "$login" | base64 | tr -d '\n')"
accept="Accept: application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json"
accept="$accept,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json"

get() { # url file; retried=1 when the first request did not return it
  retried=0
  for attempt in 1 2 3 4 5; do
    wget -q -T "$STALL" --header "$auth" --header "$accept" -O "$2" "$1" && return 0
    echo "  retry $attempt: $1" >&2
    retried=1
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
    sed 's/"digest": *"\(.*\)"/digest \1/; s/"size": *\([0-9]*\)/size \1/' | paste -d' ' - - |
    awk '$1 == "digest" { print $2, $4 } $1 == "size" { print $4, $2 }'
}

fetch() { # repo digest: the manifest and every blob below it; adds the blobs retried or slower than local to $slow
  get "$URL/v2/$1/manifests/$2" "/tmp/manifest.$2"
  if grep -q '"manifests"' "/tmp/manifest.$2"; then
    for child in $(grep -o 'sha256:[0-9a-f]\{64\}' "/tmp/manifest.$2"); do fetch "$1" "$child"; done
  else
    blobs "/tmp/manifest.$2" | while read -r blob size; do
      start=$(date +%s)
      get "$URL/v2/$1/blobs/$blob" /dev/null
      took=$(($(date +%s) - start))
      if [ "$retried" = 1 ] || [ "$took" -gt $((size / (LOCAL_MBPS * 1048576) + 1)) ]; then echo "$blob"; fi
    done > /tmp/slow
    slow=$((slow + $(wc -l < /tmp/slow)))
  fi
  rm -f "/tmp/manifest.$2"
}

warm() { # image reference
  path=${1#*/}
  digest=${path##*@}
  repo=${path%@*}
  repo=${repo%:*}
  for pass in 1 2 3 4 5 6 7 8 9 10; do
    slow=0
    began=$(date +%s)
    fetch "$repo" "$digest"
    echo "pass $pass: $1, $(($(date +%s) - began))s, $slow layers slower than local"
    [ "$slow" != 0 ] || return 0
    [ "$pass" = 10 ] || sleep 30
  done
  echo "NOT WARM: $1"
  return 1
}

for ref in $(echo "$PREWARM" | tr ',' ' '); do warm "$ref"; done
echo "prewarm done"
