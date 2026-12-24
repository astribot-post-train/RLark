#!/bin/sh
# The kernel settings and the container runtime (SOCKET) a node runs its pods with, and
# the images it starts from. Sourced after lib.sh by install.sh, control-plane.sh and upgrade.sh.

# kernel: the modules and settings a node's pod network and its pods need,
# now and at every boot, whatever container runtime the node has.
kernel() {
  for module in overlay br_netfilter; do modprobe $module || fail "the kernel has no $module module"; done
  printf '%s\n' overlay br_netfilter wireguard > /etc/modules-load.d/rlark.conf
  # inotify instances and watches are counted for the whole machine, all its
  # pods together: the kernel's 128 instances are used up by some tens of
  # pods ("too many open files"). A machine's higher limit is kept.
  {
    printf '%s\n' 'net.ipv4.ip_forward = 1' 'net.bridge.bridge-nf-call-iptables = 1'
    for limit in max_user_instances=1024 max_user_watches=524288; do
      held=$(sysctl -n "fs.inotify.${limit%=*}")
      [ "$held" -gt "${limit#*=}" ] || held=${limit#*=}
      echo "fs.inotify.${limit%=*} = $held"
    done
  } > /etc/sysctl.d/90-rlark.conf
  sysctl -q -p /etc/sysctl.d/90-rlark.conf
  # A distribution whose policy for fusermount3 names the directories it may mount in (Ubuntu 25.04 and later): the
  # kubelet's, where the pods' storage volumes (csi-driver-rclone) are FUSE mounts, gets its home directories' rules.
  if [ -e /etc/apparmor.d/fusermount3 ] && ! grep -q /var/lib/kubelet /etc/apparmor.d/local/fusermount3 2>/dev/null; then
    sed -n 's#@{HOME}/\*\*/,$#/var/lib/kubelet/**/,#p' /etc/apparmor.d/fusermount3 >> /etc/apparmor.d/local/fusermount3
    apparmor_parser -r /etc/apparmor.d/fusermount3 || fail "apparmor_parser refused /etc/apparmor.d/fusermount3"
  fi
}

OWN_SOCKET=/run/containerd-fleet/containerd.sock
# own_runtime: the bundle's containerd for the kubelet (containerd-fleet, at OWN_SOCKET): every
# node runs the runtime its installer has, whatever the machine came with. The
# machine's docker and its containerd are not touched, nor restarted.
own_runtime() {
  if [ -S $OWN_SOCKET ] && systemctl is-enabled containerd-fleet >/dev/null 2>&1; then return 0; fi
  install -d /etc/containerd-fleet
  /opt/rlark/bin/containerd config default | sed \
    -e 's#/var/lib/containerd#/var/lib/containerd-fleet#g' \
    -e 's#/run/containerd#/run/containerd-fleet#g' \
    -e 's#/etc/containerd/conf.d#/etc/containerd-fleet/conf.d#' \
    -e 's#SystemdCgroup = false#SystemdCgroup = true#' \
    -e "s#registry.k8s.io/pause:[0-9.]*#$(cat "$B"/images/pause.ref)#" \
    -e "s#^\\( *config_path = \\).*#\\1'/etc/containerd-fleet/certs.d'#" \
    > /etc/containerd-fleet/config.toml
  cat > /etc/systemd/system/containerd-fleet.service <<UNIT
[Unit]
Description=containerd for the RLark kubelet
After=network.target

[Service]
# The shim and runc are found beside it.
Environment=PATH=/opt/rlark/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ExecStart=/opt/rlark/bin/containerd --config /etc/containerd-fleet/config.toml
Type=notify
Delegate=yes
# A distribution that restricts unconfined programs (Ubuntu 24.04 and later) excepts its own runc by this profile, the
# one containerd's policy for containers takes signals from. Under it, the bundle's runc gives a container that policy's
# own label, and the programs in it may signal one another. A machine that has no such profile runs as before.
AppArmorProfile=-runc
KillMode=process
Restart=always
RestartSec=5
LimitNOFILE=1048576
TasksMax=infinity

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable --now containerd-fleet >/dev/null 2>&1 || fail "containerd-fleet did not start: journalctl -u containerd-fleet"
  changed=runtime
}

# registry: the bundle's certs.d, the machine's first trust in the site's registry,
# where the kubelet's runtime reads it (config_path may list several directories:
# the first). That runtime then asks the registry for an image without a
# credential: "not authorized" is the answer of a registry that was reached and
# is trusted. A site that names no registry has none to ask.
REGISTRY=registry.rlark.internal:5443
registry() {
  CTR=$(ctr_of "$SOCKET")
  config=$(tr '\0' '\n' < "/proc/$(socket_pid "$SOCKET")/cmdline" | sed -n '/^--config$/{n;p}')
  hosts=$("$(dirname "$CTR")/containerd" ${config:+--config "$config"} config dump |
    sed -n "s/^ *config_path = ['\"]\([^'\":]*\).*/\1/p" | head -1)
  if [ -d "$B/certs.d" ] && [ -n "$hosts" ]; then
    install -d "$hosts"
    cp -r "$B/certs.d/." "$hosts/"
  fi
  grep -q "[[:space:]]${REGISTRY%:*} # rlark names\$" /etc/hosts || return 0
  answer=$("$CTR" -a "$SOCKET" -n k8s.io images pull ${hosts:+--hosts-dir "$hosts"} "$REGISTRY/rlark/probe:none" 2>&1 | tail -1 || true)
  case $answer in
  *401*|*nauthorized*|*"authorization failed"*|*"access denied"*) ;;
  *x509*|*certificate*)
    fail "the container runtime at $SOCKET does not trust the site's registry $REGISTRY (it reads its registries'" \
      "certificates in ${hosts:-no directory: config_path is not set in ${config:-/etc/containerd/config.toml}}):" \
      "$answer" ;;
  *)
    fail "the container runtime at $SOCKET does not reach the site's registry $REGISTRY" \
      "($(getent hosts "${REGISTRY%:*}" | awk '{print $1}')): $answer" ;;
  esac
}

# import_images DIR: the archives a node needs before it can pull anything:
# DIR's, and those of DIR/<os>-<arch> for this machine's platform (the images
# the installer carries by their names, rlarkctl release archive).
import_images() {
  # This machine's platform alone: an archive saved from an image store that
  # keeps an image's index names other platforms and attestations whose
  # content it does not hold, and an import of everything fails for them.
  case $(uname -m) in aarch64) platform=linux/arm64 ;; *) platform=linux/amd64 ;; esac
  platform_dir=$(echo "$platform" | tr / -)
  # They are pinned: a kubelet under disk pressure removes the images no
  # container uses, and these are what the node cannot do without and, with
  # its registry out of reach, cannot get again.
  for archive in "$1"/*.tar "$1/$platform_dir"/*.tar; do
    [ -e "$archive" ] || continue
    "$B/bin/ctr" -a "$SOCKET" -n k8s.io images import --local --platform $platform \
      --label io.cri-containerd.pinned=pinned "$archive" > "$B/import.log" || fail "import $archive"
  done
}
