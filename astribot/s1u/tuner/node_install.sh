# shellcheck shell=bash
# node_profile.sh's install, which sources this file from beside itself, where everything it installs is.

write() {  # write PATH MODE: stdin becomes PATH if it differs, the old file backed up first
  local path=$1 mode=$2 new; new=$(cat)
  [[ -f $path && "$(<"$path")" == "$new" ]] && return
  [[ -f $path ]] && install -D -m 600 "$path" "$BACKUP$path"
  install -D -m "$mode" /dev/stdin "$path" <<<"$new"
  changed+=("$path")
}

install_profile() {
  mkdir -p "$BACKUP" "$STATE"
  write "$PROFILE" 644 < "$HERE/node_profile.env"
  source "$PROFILE"
  write "$BODIES" 644 < "$HERE/bodies.json"
  write "$HOST_CPUS" 755 < "$HERE/host_cpus.py"
  write "$LIBRARY/node_status.sh" 644 < "$HERE/node_status.sh"
  write "$LIBRARY/node_facts.sh" 644 < "$HERE/node_facts.sh"
  write "$SELF" 755 < "$HERE/node_profile.sh"
  # systemd's view of the units as they are on disk: a drop-in that removes itself at kubelet's start (an
  # uninstall's) is still loaded until a reload.
  systemctl daemon-reload
  install_cpu_drop_ins
  local configuration; configuration=$(kubelet_configuration)
  write "$KUBELET_CONFIG" 644 <<< "$configuration"
  # At boot, before k8s is up: what apply sets.
  write $UNITS/rlark-s1u-profile.service 644 < "$HERE/rlark-s1u-profile.service"
  # Every boot timed from the power button, milestone by milestone.
  write "$BOOT_REPORT" 755 < "$HERE/boot_report.py"
  write $UNITS/rlark-s1u-boot-report.service 644 < "$HERE/rlark-s1u-boot-report.service"
  systemctl daemon-reload
  systemctl enable --quiet rlark-s1u-profile.service rlark-s1u-boot-report.service
  rmdir "$BACKUP" 2>/dev/null || true
  if ((${#changed[@]})); then
    printf 'installed: %s\n' "${changed[@]}"
    [[ ! -d $BACKUP ]] || echo "backups: $BACKUP"
  fi
}

install_cpu_drop_ins() {
  # k8s's daemons (kubelet and its container runtime), whose containers start on their CPUs. "-": kubelet starts
  # whatever its step says (RLark's installer may have reset the node meanwhile).
  local unit start
  for unit in $(kubernetes_units); do
    start=
    [[ $unit != kubelet ]] || start="ExecStartPre=-$SELF kubelet"
    write $UNITS/$unit.service.d/rlark-s1u-cpu.conf 644 <<UNIT
# rlark-s1u-profile: S1U_KUBERNETES_CPUS.
[Service]
CPUAffinity=$(cpus "$S1U_KUBERNETES_CPUS")
$start
UNIT
  done
}

kubelet_configuration() {
  # The Pods' CPUs, by kubelet's own CPU manager: S1U_SDK_CPUS, S1U_DEVICE_CPUS and S1U_KUBERNETES_CPUS are
  # the Pods' pool, everything else of the host is reserved and kept out of it. Within the pool the device layer
  # keeps itself to the first two by its own affinity; kubelet cannot be made to give it exactly those (it hands
  # out this CPU's single-thread cores first). Pods without exclusive CPUs run on all but the exclusive ones, the
  # reserved CPUs too unless strict-cpu-reservation takes them out.
  # The Pods' memory together: S1U_KUBERNETES_MEMORY_MIB.
  # A changed byte here is a restart of every robot's kubelet, its comment lines included: the first keeps this
  # script's former path until something else here changes.
  local total; total=$(awk '/^MemTotal:/ {print int($2 / 1024)}' /proc/meminfo)
  cat <<CONFIG
# scripts/deploy/robot/node_profile.sh, of the host's $total MiB and $(nproc --all) CPUs.
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
cpuManagerPolicy: static
reservedSystemCPUs: "$(reserved)"
cpuManagerPolicyOptions:
  strict-cpu-reservation: "true"
systemReserved:
  memory: $((total - S1U_KUBERNETES_MEMORY_MIB))Mi
# Stated whole: a kubelet given some thresholds drops its defaults for the others.
evictionHard:
  memory.available: ${S1U_EVICTION_MEMORY_MIB}Mi
  nodefs.available: 10%
  nodefs.inodesFree: 5%
  imagefs.available: 15%
  imagefs.inodesFree: 5%
imageGCHighThresholdPercent: $S1U_IMAGE_GC_HIGH_PERCENT
imageGCLowThresholdPercent: $S1U_IMAGE_GC_LOW_PERCENT
imageMaximumGCAge: $S1U_IMAGE_GC_MAXIMUM_AGE
CONFIG
}

within() {  # within LIST ALLOWED: every CPU of LIST is one of ALLOWED
  local cpu
  for cpu in $(cpus "$1"); do [[ " $(cpus "$2") " == *" $cpu "* ]] || return 1; done
}

reserved() {  # every CPU of the host that no Pod may use, as a CPU list
  local cpu list=()
  for cpu in $(seq 0 $(($(nproc --all) - 1))); do
    within "$cpu" "$S1U_SDK_CPUS,$S1U_DEVICE_CPUS,$S1U_KUBERNETES_CPUS" || list+=("$cpu")
  done
  ranges "$(IFS=,; echo "${list[*]}")"
}
