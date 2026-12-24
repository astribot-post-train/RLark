#!/bin/sh
# What an installer's bundle takes from this directory, laid into BUNDLE for build.sh and
# Dockerfile.installer alike: the scripts, the tag a node says it was installed from
# (rlark.io/node-install-spec) and, with CA_FILE, the first trust in the site's registry.
#
#   lay-out-bundle.sh BUNDLE TAG [CA_FILE]
set -eu
bundle=$1 tag=$2 ca=${3:-}
here=$(dirname "$0")
for script in "$here"/*.sh; do
  case ${script##*/} in build.sh|lay-out-bundle.sh) ;; *) install -m 755 "$script" "$bundle/" ;; esac
done
echo "$tag" > "$bundle/tag"
[ -n "$ca" ] || exit 0
# Byte for byte what registry-trust writes: the CA beside hosts.toml, named relative to
# it, so that the two fit under any runtime's config_path.
certs="$bundle/certs.d/registry.rlark.internal:5443"
mkdir -p "$certs"
printf '%s\n' "$(cat "$ca")" > "$certs/ca.crt"
install -m 644 "$here/hosts.toml" "$certs/"
