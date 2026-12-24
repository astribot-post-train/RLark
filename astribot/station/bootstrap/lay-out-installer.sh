#!/bin/sh
# What Dockerfile.installer makes of BASE's bundle (/base), the installer images (/installer-images) and the tree's
# programs (/out): the image's /bundle and /station-bootstrap, and the artifact /artifact/<tag>.bundle.tar. Run from the
# repository's root; SUFFIX and REGISTRY_CA are Dockerfile.installer's arguments.
set -eu
[ -n "${SUFFIX:-}" ] || { echo "SUFFIX is required" >&2; exit 1; }
ls /installer-images/*/installer.tar >/dev/null
mkdir /bundle /artifact
tar -C /bundle -xf /base/*.bundle.tar
cp -r /installer-images/. /bundle/images/
ca=
if [ -n "${REGISTRY_CA:-}" ]; then
  ca=/out/registry-ca.crt
  echo "$REGISTRY_CA" | base64 -d > "$ca"
fi
tag="$(cut -d- -f1-2 /bundle/tag)-$SUFFIX"
sh astribot/station/bootstrap/lay-out-bundle.sh /bundle "$tag" /out "/artifact/$tag.bundle.tar" "$ca"
install -m 755 /out/station-bootstrap /station-bootstrap
