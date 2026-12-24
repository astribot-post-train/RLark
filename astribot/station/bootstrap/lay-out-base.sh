#!/bin/sh
# What Dockerfile.base makes of the parts it has downloaded: the images saved into archives, the programs unpacked,
# and all of it packed as the installer's base. In /bundle are kubeadm, kubelet, kubectl, runc and calico.yaml, in
# /work the archives of containerd and of the CNI plugins; the base is /artifact/install-<VERSION>.bundle.tar.
# VERSION, CALICO, REGISTRY and IMAGES are Dockerfile.base's arguments.
set -eu

# images_wanted: the images Kubernetes and calico.yaml run.
images_wanted() {
  /bundle/bin/kubeadm config images list --kubernetes-version "$VERSION"
  sed -n 's/^ *image: *"\{0,1\}\([^"]*\)"\{0,1\} *$/\1/p' /bundle/manifests/calico.yaml
}
check_images() {
  [ "$(printf '%s\n' $IMAGES | awk 'NR % 3 == 2' | sort)" = "$(images_wanted | sort -u)" ] ||
    { echo "IMAGES are not the images of Kubernetes $VERSION and calico.yaml $CALICO" >&2; exit 1; }
}

# save_images ARCHIVE NAME MIRROR...: each image saved alone (skopeo writes one image to a docker-archive) and
# unpacked into the directory of its archive.
save_images() {
  n=0
  while [ $# -gt 0 ]; do
    n=$((n + 1))
    skopeo --insecure-policy copy -q --src-tls-verify=false "docker://$REGISTRY/$3" "docker-archive:/work/$n.tar:$2"
    mkdir -p "/work/$1.d"
    tar -C "/work/$1.d" -xf "/work/$n.tar"
    mv "/work/$1.d/manifest.json" "/work/$1.d/manifest-$n.json"
    rm "/work/$n.tar"
    shift 3
  done
}

# pack DIRECTORY ARCHIVE: the same bytes from the same files.
pack() { tar -C "$1" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf "$2" .; }

# join_archives: the images of an archive with their manifest.json entries joined: what docker save writes of several.
join_archives() {
  for directory in $(find /work -name '*.d'); do
    jq -s add "$directory"/manifest-*.json > "$directory/manifest.json"
    rm "$directory"/manifest-*.json "$directory/repositories"
    archive=${directory#/work/}
    archive=/bundle/images/${archive%.d}.tar
    mkdir -p "$(dirname "$archive")"
    pack "$directory" "$archive"
  done
}

unpack_programs() {
  tar -xzf /work/containerd.tar.gz -C /bundle/bin --strip-components=1 bin/containerd bin/containerd-shim-runc-v2 bin/ctr
  mkdir /work/cni /bundle/cni
  tar -xzf /work/cni.tgz -C /work/cni
  find /work/cni -maxdepth 1 -type f -perm -u+x -exec install -m 755 {} /bundle/cni/ \;
}

check_images
save_images $IMAGES
join_archives
printf '%s\n' $IMAGES | grep '/pause:' > /bundle/images/pause.ref
unpack_programs
rm -rf /work
echo "install-$VERSION" > /bundle/tag
mkdir /artifact
pack /bundle "/artifact/install-$VERSION.bundle.tar"
