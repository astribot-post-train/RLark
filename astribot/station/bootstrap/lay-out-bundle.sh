#!/bin/sh
# What an installer's bundle takes from this tree, laid into BUNDLE for build.sh and Dockerfile.installer alike:
# station-gateway from PROGRAMS, the scripts, the two it shares with RLark's addons, the tag a node says it was installed
# from (rlark.io/node-install-spec) and, with CA_FILE, the first trust in the site's registry. ARCHIVE is the bundle as it
# lies on a machine, with PROGRAMS' station-bootstrap beside its files: the same bytes from the same files.
#
#   lay-out-bundle.sh BUNDLE TAG PROGRAMS ARCHIVE [CA_FILE]
set -eu
bundle=$1 tag=$2 programs=$3 archive=$4 ca=${5:-}
here=$(dirname "$0")
install -m 755 "$programs/station-gateway" "$bundle/bin/"
for script in "$here"/*.sh; do
  case ${script##*/} in build.sh|lay-out-*.sh) ;; *) install -m 755 "$script" "$bundle/" ;; esac
done
for script in mount-unit.sh volume-image.sh; do
  install -m 755 "$here/../../../apps/rlark/pkg/addons/astribot_shared/$script" "$bundle/"
done
echo "$tag" > "$bundle/tag"
if [ -n "$ca" ]; then
  # Byte for byte what registry-trust writes: the CA beside hosts.toml, named relative to
  # it, so that the two fit under any runtime's config_path.
  certs="$bundle/certs.d/registry.rlark.internal:5443"
  mkdir -p "$certs"
  printf '%s\n' "$(cat "$ca")" > "$certs/ca.crt"
  install -m 644 "$here/hosts.toml" "$certs/"
fi
install -m 755 "$programs/station-bootstrap" "$bundle/"
tar -C "$bundle" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf "$archive" .
rm "$bundle/station-bootstrap"
