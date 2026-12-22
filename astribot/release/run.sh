#!/bin/bash
# A build on the management machine, as root, of the tree build.sh sent into WORK
# (/var/lib/rlark/release/builds/<name>: rlark.tar, the git archive of RLARK_COMMIT, unpacked into rlark/). build.sh
# holds /var/lib/rlark/release/builds/lock from before it lays WORK down until this ends: one build at a time.
#   run.sh release WORK RLARK_COMMIT FLEET_COMMIT   the release ci-<r7>-<f7>
#   run.sh base WORK RLARK_COMMIT                   the installer's base of the tree's Kubernetes version
# A release:
#   1. the public images the Dockerfiles start from, into the site's registry's mirror/… (the file mirror, skopeo);
#   2. RLark's tests (Dockerfile.test, s1u-robot's --target test), then its images (the file images), pushed into the
#      office registry at its local entry (127.0.0.1:5443, which every node names registry.rlark.internal:5443);
#   3. the release's command: rlarkctl of the rlark-server image built (WORK/rlarkctl);
#   4. the live environment's installer and upgrade bundle: Dockerfile.installer over environments/live.yaml's
#      installer.base, with its registry's CA, over the tree's installer images of each platform (rlarkctl release
#      archive), as an artifact (installer-live) and as an image (rlark/node-bootstrap, hack/upgrade-cluster.sh IMAGE);
#   5. Fleet's robot image of FLEET_COMMIT, which Fleet's build Jobs push into the cloud's registry
#      (fleet/robot:<f7>), copied into the site's registry by its digest; not there, it stops the build. Fleet's
#      other images are the base release's, as all are when FLEET_COMMIT is the base's (a release of RLark alone);
#   6. the release: environments/live.yaml's with these images and the tree's pins and Addon versions (rlarkctl
#      release candidate), WORK/rlark/astribot/release/releases/<name>.yaml;
#   7. every image built here copied by digest into the cloud's registry (registry.source), which the cloud's cluster
#      pulls from and Station's installer is read from (rlarkctl release copy).
# The base: Dockerfile.base into rlark/staging-artifact:install-<version>-<r7>, an environment's next installer.base.
# BuildKit runs in a container of BUILD_MEMORY GB (6), BUILD_CPUS CPUs (4) and BUILD_PARALLELISM steps and Go packages
# at once (2): the machine also runs the control plane and a cluster's node, and a
# build step starts only once BUILD_MEMORY GB and BUILD_RESERVE GB (3) more for them are available, waited for
# up to BUILD_WAIT minutes (120). Fleet's own BuildKit on this machine is not bounded by these: the two are not run at
# once. VITE_STATION_WHEP and VITE_STATION_WHEP_NODES, the console's camera options, come from build.sh. The build's log
# is WORK/build.log.
set -euo pipefail
what=$1 WORK=$2 RLARK_COMMIT=$3 FLEET_COMMIT=${4:-}
MEMORY=${BUILD_MEMORY:-6} RESERVE=${BUILD_RESERVE:-3} CPUS=${BUILD_CPUS:-4} PARALLELISM=${BUILD_PARALLELISM:-2} WAIT=${BUILD_WAIT:-120}
LOCAL=127.0.0.1:5443 REGISTRY=registry.rlark.internal:5443
TREE=$WORK/rlark RELEASE=$WORK/rlark/astribot/release
RLARKCTL=$WORK/rlarkctl
# Where Go modules and npm packages come from; a Dockerfile without the argument takes no notice.
PACKAGE_MIRRORS=(--opt build-arg:GOPROXY=https://goproxy.cn --opt build-arg:NPM_REGISTRY=https://registry.npmmirror.com/)
# What the build has made so far: the release's components (--image component=reference …), and every reference pushed.
images=() built=()

check_camera_options() {
  local label='[a-z0-9]([-a-z0-9]*[a-z0-9])?'
  local node="$label(\.$label)*"
  case $VITE_STATION_WHEP in
    0) VITE_STATION_WHEP_NODES= ;;
    1) [[ $VITE_STATION_WHEP_NODES =~ ^$node(,$node)*$ ]] || {
      echo "VITE_STATION_WHEP=1 requires comma-separated Kubernetes node names in VITE_STATION_WHEP_NODES" >&2
      exit 1
    } ;;
    *) echo "VITE_STATION_WHEP must be 0 or 1" >&2; exit 1 ;;
  esac
}

failed() { tail -50 "$WORK/$1"; echo "FAILED: $2 ($WORK/$1)"; exit 1; }

# yaml_value <file> <section> <key>: the plain value of a key directly in a top-level section.
yaml_value() { awk -v section="$2:" -v key="$3:" '/^[^ #]/ {inside = $1 == section; next} inside && $1 == key {print $2; exit}' "$1"; }

# mirrored <name, or its repository alone>: that image of the file mirror, as repository@digest.
mirrored() {
  awk -v name="$1" '{split($1, image, ":"); split($2, source, "@")} $1 == name || image[1] == name {print image[1] "@" source[2]; exit}' "$RELEASE/mirror"
}
# base_image <the Dockerfile's argument> <name in the file mirror>: BuildKit's option for an image a build starts from.
base_image() { echo "--opt=build-arg:$1=$REGISTRY/$(mirrored "$2")"; }

# wait_for_memory <what waits>
wait_for_memory() {
  local available waited=0 needed=$((MEMORY + RESERVE))
  while available=$(awk '/^MemAvailable:/ {print int($2 / 1048576)}' /proc/meminfo); (( available < needed )); do
    if (( waited >= WAIT * 60 )); then
      echo "stopped before $1: $available GB of memory available after $WAIT minutes, $needed GB needed (BUILD_MEMORY, BUILD_RESERVE, BUILD_WAIT)"
      return 1
    fi
    (( waited % 600 )) || echo "waiting before $1: $available GB of memory available, $needed GB needed"
    sleep 30; waited=$((waited + 30))
  done
}

# Every file an image holds, and the image itself, is dated 0 (SOURCE_DATE_EPOCH, rewrite-timestamp): the same content
# is the same image whichever commit it is of, and a release changes only the components whose content changed.
# build <Dockerfile> [buildctl options]; once more if it fails: a package mirror that drops a connection (goproxy.cn's
# GOAWAY) fails a download that the second attempt takes from BuildKit's cache onwards.
build() {
  local attempt
  for attempt in 1 2; do
    wait_for_memory "$1" || return 1
    docker exec rlark-build buildctl build --progress plain --frontend dockerfile.v0 \
      --local "context=$TREE" --local "dockerfile=$TREE/$(dirname "$1")" \
      --opt "filename=$(basename "$1")" --opt build-arg:SOURCE_DATE_EPOCH=0 "${@:2}" && return
  done
  return 1
}
push() { echo "type=image,name=$LOCAL/$1,push=true,registry.insecure=true,rewrite-timestamp=true"; }
digest() { skopeo inspect --tls-verify=false --format '{{.Digest}}' "docker://$LOCAL/$1"; }

# 1. The base images the registry lacks, copied as they are (Docker Hub limits what is asked of it).
mirror_base_images() {
  local mirror source
  while read -r mirror source; do
    [[ -n $mirror && $mirror != \#* ]] || continue
    skopeo inspect --raw --tls-verify=false "docker://$LOCAL/${mirror%%:*}@${source#*@}" > /dev/null 2>&1 ||
      skopeo --insecure-policy copy -q --preserve-digests --retry-times 3 --dest-tls-verify=false "docker://$source" "docker://$LOCAL/$mirror"
  done < "$RELEASE/mirror"
}

# BuildKit, bounded, reading the site's registry's mirror/… at its local entry.
start_buildkit() {
  local buildkit
  wait_for_memory BuildKit
  cat > "$WORK/buildkitd.toml" <<TOML
[worker.oci]
  max-parallelism = $PARALLELISM
  gc = true
  reservedSpace = "10GB"
  maxUsedSpace = "40GB"
[registry."$REGISTRY"]
  mirrors = ["$LOCAL"]
[registry."$LOCAL"]
  http = true
TOML
  buildkit=$(mirrored mirror/buildkit)
  docker rm -f rlark-build > /dev/null 2>&1 || true
  docker run -d --name rlark-build --privileged --network host \
    --memory "${MEMORY}g" --memory-swap "${MEMORY}g" --cpus "$CPUS" \
    -v /var/lib/rlark/release/buildkit:/var/lib/buildkit -v "$WORK:$WORK" \
    "$LOCAL/$buildkit" --config "$WORK/buildkitd.toml" --allow-insecure-entitlement network.host > /dev/null
  trap 'docker rm -f rlark-build > /dev/null' EXIT
  timeout 120 bash -c 'until docker exec rlark-build buildctl debug workers > /dev/null 2>&1; do sleep 1; done'
}

build_base() {
  local dockerfile=astribot/station/bootstrap/Dockerfile.base tag
  tag=install-$(sed -n 's/^ARG VERSION=//p' "$TREE/$dockerfile")-${RLARK_COMMIT:0:7}
  # Its images are read from the site's registry's local entry, which the build's steps reach on the host's network.
  build "$dockerfile" --allow network.host \
    --output "$(push "rlark/staging-artifact:$tag")" > "$WORK/build-base.log" 2>&1 || failed build-base.log "the installer's base"
  echo "base $REGISTRY/rlark/staging-artifact@$(digest "rlark/staging-artifact:$tag"): environments/live.yaml's installer.base, for the releases built after it"
}

# 2. Tests, then images.
run_tests() {
  build astribot/release/Dockerfile.test \
    "$(base_image GO_IMAGE mirror/golang:1.26)" "$(base_image NODE_IMAGE mirror/node)" \
    "${PACKAGE_MIRRORS[@]}" --opt "build-arg:GOFLAGS=-p=$PARALLELISM" \
    --output "type=local,dest=$WORK/tests" > "$WORK/tests.log" 2>&1 || failed tests.log "RLark's tests"
  build astribot/s1u/Dockerfile --opt target=test > "$WORK/tests-s1u.log" 2>&1 || failed tests-s1u.log "s1u-robot's tests"
  echo "tests passed: $(grep -c '^ok' "$WORK/tests/go-tests.log") Go packages, the console's, s1u-robot's ($(grep -o '[0-9]* passed' "$WORK/tests-s1u.log" | tail -1))"
}

build_images() {
  local repository dockerfile components bases base options component reference log
  while read -r repository dockerfile components bases; do
    [[ -n $repository && $repository != \#* ]] || continue
    options=("${PACKAGE_MIRRORS[@]}")
    for base in $bases; do options+=("$(base_image "${base%%=*}" "${base#*=}")"); done
    if [[ $repository == rlark/rlark-ui ]]; then
      options+=(--opt "build-arg:VITE_STATION_WHEP=$VITE_STATION_WHEP" --opt "build-arg:VITE_STATION_WHEP_NODES=$VITE_STATION_WHEP_NODES")
    fi
    log=build-${repository#*/}.log
    build "$dockerfile" "${options[@]}" --output "$(push "$repository:$TAG")" > "$WORK/$log" 2>&1 || failed "$log" "the image $repository"
    reference=$REGISTRY/$repository@$(digest "$repository:$TAG")
    built+=("$reference")
    for component in ${components//,/ }; do images+=(--image "$component=$reference"); done
    echo "image $reference"
  done < "$RELEASE/images"
}

# 3. The release's command, out of the rlark-server image just built.
extract_rlarkctl() {
  local server local_server container
  server=$(printf '%s\n' "${images[@]}" | sed -n 's/^rlark-server=//p')
  local_server=$LOCAL/${server#"$REGISTRY"/}
  container=$(docker create "$local_server" rlarkctl)
  docker cp "$container:/usr/local/bin/rlarkctl" "$RLARKCTL" || { echo "FAILED: $server holds no usr/local/bin/rlarkctl"; exit 1; }
  docker rm "$container" > /dev/null
  docker rmi "$local_server" > /dev/null
  echo "the release's command: rlarkctl of $server"
}

# 4. The live environment's installer and upgrade bundle.
archive_installer_images() {
  local platform name
  rm -rf "$WORK/installer-images"
  for platform in linux/amd64 linux/arm64; do
    name=${platform/\//-}
    mkdir -p "$WORK/installer-images/$name"
    "$RLARKCTL" release archive --registry-address "http://$LOCAL" --tree "$WORK/rlark.tar" --platform "$platform" \
      --output "$WORK/installer-images/$name/installer.tar" > "$WORK/installer-images-$name.log" 2>&1 ||
      failed "installer-images-$name.log" "the installer's images of $platform"
  done
}

# build_installer <Dockerfile.installer's target> <repository>: leaves what it pushed in $reference.
build_installer() {
  local target=$1 repository=$2 live=$RELEASE/environments/live.yaml log=build-installer-$1.log
  build astribot/station/bootstrap/Dockerfile.installer \
    --local "installer-images=$WORK/installer-images" --opt context:installer-images=local:installer-images \
    --opt "target=$target" --opt "build-arg:BASE=$(yaml_value "$live" installer base)" --opt "build-arg:SUFFIX=${RLARK_COMMIT:0:7}-live" \
    --opt "build-arg:REGISTRY_CA=$(base64 -w0 "$RELEASE/environments/$(yaml_value "$live" installer registryCA)")" \
    --output "$(push "$repository:$TAG-installer-live")" > "$WORK/$log" 2>&1 || failed "$log" "the installer, $target"
  reference=$REGISTRY/$repository@$(digest "$repository:$TAG-installer-live")
  built+=("$reference")
  echo "installer ($target) $reference"
}

# 5. Fleet's robot image; a release of RLark alone (the base's Fleet commit) keeps the base's.
copy_fleet_image() {
  local fleet=${FLEET_COMMIT:0:7} reference
  if [[ $FLEET_COMMIT == "$(yaml_value "$BASE" source fleet)" ]]; then
    echo "Fleet's images of $fleet: the base release's"
    return
  fi
  reference=$("$RLARKCTL" release copy -e environments/live.yaml --to site "fleet/robot:$fleet") ||
    { echo "FAILED: Fleet's robot of $fleet, copied from the cloud's registry"; exit 1; }
  images+=(--image "fleet-robot=$reference")
  echo "Fleet's robot of $fleet: $reference"
}

check_camera_options
exec > >(tee -a "$WORK/build.log") 2>&1
mirror_base_images
start_buildkit
if [[ $what == base ]]; then
  build_base
  exit 0
fi

NAME=ci-${RLARK_COMMIT:0:7}-${FLEET_COMMIT:0:7} TAG=ci-${RLARK_COMMIT:0:7}
BASE=$RELEASE/environments/$(awk '/^release:/ {print $2}' "$RELEASE/environments/live.yaml")
run_tests
build_images
extract_rlarkctl
archive_installer_images
build_installer artifact rlark/staging-artifact
images+=(--image "installer-live=$reference")
build_installer image rlark/node-bootstrap
docker rm -f rlark-build > /dev/null && trap - EXIT
rm -rf "$WORK/installer-images"
cd "$RELEASE"
copy_fleet_image

# 6. The release.
CANDIDATE=$("$RLARKCTL" release candidate --base "$BASE" --tree "$WORK/rlark.tar" --name "$NAME" --fleet "$FLEET_COMMIT" "${images[@]}")
echo "release $CANDIDATE"

# 7. The images built here, in the cloud's registry too.
"$RLARKCTL" release copy -e environments/live.yaml --to source "${built[@]}"

cat <<EOF
built $NAME in $WORK. Going live, on this machine as root (--dry-run first prints what each stage would change):
  cd $RELEASE && $RLARKCTL release apply -e environments/live.yaml -r releases/$NAME.yaml --tree $WORK/rlark.tar --dry-run
  cd $RELEASE && $RLARKCTL release apply -e environments/live.yaml -r releases/$NAME.yaml --tree $WORK/rlark.tar
Then releases/$NAME.yaml is committed beside the others, environments/live.yaml's release: naming it.
EOF
