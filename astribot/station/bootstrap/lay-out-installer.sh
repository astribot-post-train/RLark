#!/bin/sh
# What Dockerfile.installer makes of BASE's bundle (/base), the installer images (/installer-images) and the tree's
# programs (/out): the image's /bundle and /station-bootstrap, and the artifact /artifact/<tag>.bundle.tar. Run from the
# repository's root; SUFFIX and REGISTRY_CA are Dockerfile.installer's arguments.
set -eu
[ -n "${SUFFIX:-}" ] || { echo "SUFFIX is required" >&2; exit 1; }
ls /installer-images/*/installer.tar >/dev/null
mkdir /bundle
tar -C /bundle -xf /base/*.bundle.tar
rm -f /bundle/station-bootstrap
cp -r /installer-images/. /bundle/images/
install -m 755 /out/station-gateway /bundle/bin/station-gateway
ca=
if [ -n "${REGISTRY_CA:-}" ]; then
  ca=/out/registry-ca.crt
  echo "$REGISTRY_CA" | base64 -d > "$ca"
fi
tag="$(cut -d- -f1-2 /bundle/tag)-$SUFFIX"
sh astribot/station/bootstrap/lay-out-bundle.sh /bundle "$tag" "$ca"
install -m 755 /out/station-bootstrap /station-bootstrap
# The artifact has the program beside the bundle's files, as they lie on a machine.
mkdir /artifact
cp -a /bundle /artifact/files
install -m 755 /out/station-bootstrap /artifact/files/station-bootstrap
tar -C /artifact/files --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf "/artifact/$tag.bundle.tar" .
rm -rf /artifact/files
