#!/usr/bin/env bash
# The S1U robot x86 follows its node profile (node_profile.env), as root in the host's namespaces, run by the node
# tuner (node_tuner.py) of the Addon s1u-robot. One profile for every S1U x86: nothing here names a robot.
#   install [node_profile.env]  the host's files (kubelet's and its runtime's drop-ins, kubelet's CPU manager and
#                       reserved memory, the boot units), each change backed up under /var/backups/rlark-s1u; restarts nothing
#   apply               the running host: CPUs, governor, ports, CPU shares, the scheduler, the robot's interface; what
#                       it found first is kept for park (the boot unit runs it too)
#   park                the running host as apply found it, the boot unit off: the robot is its vendor's
#   kubelet             before kubelet starts: a CPU manager state of another configuration removed
#   status              each rule against the running host: ok, DRIFT, or KUBELET (holds after kubelet's restart)
#   facts               what this host is, for the node's specification (node_spec.py)
#   ssh-keys            what this x86 is known by, as JSON
#   up host|kubelet     why that restart cannot be made yet (the driver runs; for the host's, the motors are on)
#   restart-kubelet     restarts kubelet unless the vendor's driver runs
#   uninstall           the host's files as before the profile, from its next boot
#   reboot              the vendor's restart of the robot (Orin and x86) unless the driver runs or the motors are on
set -Eeuo pipefail

HERE=$(dirname "$(realpath "${BASH_SOURCE[0]}")")  # what install takes is beside this script
PROFILE=/etc/rlark/s1u/node_profile.env
BODIES=/etc/rlark/s1u/bodies.json  # each body's cameras: the one list the device layer and the video read
SELF=/usr/local/sbin/rlark-s1u-profile
HOST_CPUS=/usr/local/sbin/rlark-s1u-host-cpus
BOOT_REPORT=/usr/local/sbin/rlark-s1u-boot-report
UNITS=/etc/systemd/system
KUBELET_CONFIG=/etc/kubernetes/kubelet.conf.d/50-rlark-s1u.conf
CPU_MANAGER_STATE=/var/lib/kubelet/cpu_manager_state
STATE=/run/rlark/s1u
SCHEDULER=/sys/kernel/debug/sched  # the fair scheduler's tunables (kernel 5.13 on)
NOMACHINE_CONFIG=/usr/NX/etc/server.cfg  # NoMachine's server, the vendor's remote desktop
BEFORE=$STATE/before  # the host's values as apply found them this boot
BACKUP=/var/backups/rlark-s1u/$(date +%Y%m%d-%H%M%S)
OPERATOR=" rlark-operator:"  # the comment that starts each of people's keys the node tuner hands over
changed=()

cpus() {  # "0-1,6-7" as "0 1 6 7"
  local part; for part in ${1//,/ }; do seq -s ' ' "${part%-*}" "${part#*-}"; done | xargs
}

write() {  # write PATH MODE: stdin becomes PATH if it differs, the old file backed up first
  local path=$1 mode=$2 new; new=$(cat)
  [[ -f $path && "$(<"$path")" == "$new" ]] && return
  [[ -f $path ]] && install -D -m 600 "$path" "$BACKUP$path"
  install -D -m "$mode" /dev/stdin "$path" <<<"$new"
  changed+=("$path")
}

within() {  # within LIST ALLOWED: every CPU of LIST is one of ALLOWED
  local cpu
  for cpu in $(cpus "$1"); do [[ " $(cpus "$2") " == *" $cpu "* ]] || return 1; done
}

allowed() {  # the CPUs a thread may run on: allowed /proc/PID or /proc/PID/task/TID
  awk '/^Cpus_allowed_list:/ {print $2}' "$1/status" 2>/dev/null
}

install_profile() {
  mkdir -p "$BACKUP" "$STATE"
  write "$PROFILE" 644 < "${1:-$HERE/node_profile.env}"
  source "$PROFILE"
  write "$BODIES" 644 < "$HERE/bodies.json"
  write "$HOST_CPUS" 755 < "$HERE/host_cpus.py"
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
# scripts/deploy/robot/node_profile.sh: S1U_KUBERNETES_CPUS.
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
  # out this CPU's single-thread cores first: device_pod.yaml). Pods without exclusive CPUs run on all but the
  # exclusive ones, the reserved CPUs too unless strict-cpu-reservation takes them out.
  # The Pods' memory together: S1U_KUBERNETES_MEMORY_MIB.
  # A changed byte here is a restart of every robot's kubelet, its comment lines included.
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

kubernetes_units() {  # kubelet and the container runtime it talks to (kubelet's configuration names its socket)
  local socket pid
  socket=$(sed -n 's|^containerRuntimeEndpoint: *"\{0,1\}unix://\([^"]*\)"\{0,1\}$|\1|p' /var/lib/kubelet/config.yaml)
  pid=$(ss -Hxlp | awk -v socket="$socket" '$5 == socket' | grep -o 'pid=[0-9]*' | head -1)
  echo "kubelet $(ps -o unit= -p "${pid#pid=}" | sed 's/\.service$//')"
}

ranges() {  # "3-5,8-9" as the kernel prints a CPU list
  cpus "$1" | tr ' ' '\n' | sort -n | awk 'NR == 1 {a = b = $1; next} $1 == b + 1 {b = $1; next}
    {printf "%s%s", sep, (a == b ? a : a "-" b); sep = ","; a = b = $1} END {printf "%s%s\n", sep, (a == b ? a : a "-" b)}'
}

reserved() {  # every CPU of the host that no Pod may use, as a CPU list
  local cpu list=()
  for cpu in $(seq 0 $(($(nproc --all) - 1))); do
    within "$cpu" "$S1U_SDK_CPUS,$S1U_DEVICE_CPUS,$S1U_KUBERNETES_CPUS" || list+=("$cpu")
  done
  ranges "$(IFS=,; echo "${list[*]}")"
}

kubelet() {
  # kubelet refuses to start on the state file of another CPU manager policy, or of other reserved CPUs or policy
  # options than its configuration's now (a profile written since, e.g. for a newer kubelet): it then starts from
  # none and assigns the running containers again. Which configuration the state is of is kept beside it (kubelet
  # rewrites the state at every container, so its age says nothing); status reads it as what kubelet runs with.
  if ! grep -q '"policyName":"static"' $CPU_MANAGER_STATE 2>/dev/null || ! started_with_its_configuration; then
    rm -f $CPU_MANAGER_STATE
  fi
  sha256sum < $KUBELET_CONFIG > $CPU_MANAGER_STATE.profile
}

started_with_its_configuration() {
  [[ $(sha256sum < $KUBELET_CONFIG) == "$(cat $CPU_MANAGER_STATE.profile 2>/dev/null)" ]]
}

uninstall() {
  # Remove everything the current profile installs, keeping a backup under $BACKUP.
  mkdir -p "$BACKUP"
  [[ ! -f $PROFILE ]] || { source "$PROFILE"; operator_keys remove; }
  systemctl disable --quiet rlark-s1u-profile.service rlark-s1u-boot-report.service 2>/dev/null || true
  local path
  # The last line is an earlier profile version's: the sysctl drop-in, the CPU drop-ins of system.conf.d and slice.d.
  for path in "$PROFILE" "$BODIES" $UNITS/*.service.d/rlark-s1u-cpu.conf $KUBELET_CONFIG \
      $UNITS/rlark-s1u-profile.service $UNITS/rlark-s1u-boot-report.service \
      "$BOOT_REPORT" "$HOST_CPUS" "$SELF" $CPU_MANAGER_STATE.profile \
      /etc/sysctl.d/90-rlark-s1u.conf /etc/systemd/system.conf.d/rlark-s1u.conf $UNITS/*.slice.d/rlark-s1u-cpu.conf; do
    [[ -f $path ]] || continue
    install -D -m 600 "$path" "$BACKUP$path"
    rm "$path"
    changed+=("$path")
  done
  rmdir --ignore-fail-on-non-empty /etc/rlark/s1u $UNITS/*.service.d $UNITS/*.slice.d 2>/dev/null || true
  rm -rf /var/lib/rlark/s1u
  restore_grub
  # kubelet refuses to start without the static policy on the state the static policy left. For its next start
  # only: the state goes, and this line with it.
  if [[ -f $CPU_MANAGER_STATE ]] && ! grep -q '"policyName":"none"' $CPU_MANAGER_STATE; then
    install -D -m 644 /dev/stdin $UNITS/kubelet.service.d/rlark-s1u-cpu.conf <<UNIT
# Left by rlark-s1u-profile uninstall for kubelet's next start, which removes it.
[Service]
ExecStartPre=-/bin/rm -f $CPU_MANAGER_STATE $UNITS/kubelet.service.d/rlark-s1u-cpu.conf
UNIT
  fi
  systemctl daemon-reload
  rmdir "$BACKUP" 2>/dev/null || true
  ((${#changed[@]} == 0)) || printf 'removed: %s\n' "${changed[@]}"
}

restore_grub() {
  # An earlier profile version set the kernel's command line: the vendor's, where that version backed it up.
  local backups original
  backups=(/var/backups/rlark-s1u/*/etc/default/grub)
  original=${backups[0]}
  if [[ -f $original ]] && ! cmp -s "$original" /etc/default/grub; then
    install -D -m 600 /etc/default/grub "$BACKUP/etc/default/grub"
    install -m 644 "$original" /etc/default/grub
    update-grub
    changed+=("/etc/default/grub: $(grep '^GRUB_CMDLINE_LINUX_DEFAULT=' /etc/default/grub) (from $original)")
  fi
}

facts() {
  # What this host is, for the node's specification (node_spec.py): "<scope> <name>=<value>" lines. model: the same
  # on every S1U; site: on every robot of a site; body: of a body type; record: one node's own, in no fingerprint.
  source "$PROFILE"
  local runtime pid config kubelet body=$S1U_VENDOR_BODY_PARAMETERS
  runtime=$(kubernetes_units | cut -d' ' -f2)
  pid=$(systemctl show -p MainPID --value "$runtime")
  kubelet=$(systemctl show -p MainPID --value kubelet)
  config=$(tr '\0' '\n' < "/proc/$pid/cmdline" | grep -A1 -x -- --config | tail -1)
  echo "model os=$(. /etc/os-release; echo "$ID $VERSION_ID")"
  echo "model kernel=$(uname -r)"
  echo "model machine=$(cat /sys/class/dmi/id/product_name), $(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2 | xargs), $(nproc --all) CPUs, $(awk '/^MemTotal:/ {print int($2 / 1048576 + 0.5)}' /proc/meminfo) GiB"
  echo "model vendor software=$(sha256sum < "$S1U_VENDOR_VERSION" | cut -c1-16)"
  echo "model container runtime version=$("/proc/$pid/exe" --version | awk '{print $3}' | sed 's/^v//')"
  echo "model container runtime=$(readlink "/proc/$pid/exe") $(tr '\0' ' ' < "/proc/$pid/cmdline" | cut -d' ' -f2- | xargs)"
  echo "model container runtime configuration=$(sha256sum < "$config" | cut -c1-16)"
  echo "model kubelet=$("/proc/$kubelet/exe" --version | awk '{print $2}') $(readlink "/proc/$kubelet/exe")"
  # Its arguments but the ones that are this node's: its name, its address, the labels it registers with.
  echo "model kubelet arguments=$(tr '\0' '\n' < "/proc/$kubelet/cmdline" | tail -n +2 | grep -v -e '^--node-ip=' -e '^--hostname-override=' -e '^--node-labels=' | xargs)"
  echo "model kernel isolation=$(tr ' ' '\n' < /proc/cmdline | grep -E '^(isolcpus|rcu_nocbs|systemd.unified_cgroup_hierarchy)=' | xargs)"
  echo "model node profile=$(cat "$PROFILE" "$KUBELET_CONFIG" | sha256sum | cut -c1-16)"
  # A credential is a value: a key of containerd's registry configuration given one (its empty section header
  # [...registry.auths] is none), or kubelet's own file.
  echo "model registry credentials on the node=$(
    { grep -qiE '^\s*(auth|username|password|identitytoken)\s*=' "$config" || [[ -e /var/lib/kubelet/config.json ]]; } \
      && echo present || echo none)"
  echo "site trusted registries=$(ls "$(dirname "$config")/certs.d" 2>/dev/null | xargs)"
  # The file kubelet gives its Pods' resolver from: its configuration file, or a later fragment of its directory
  # (RLark's installer sets it there).
  echo "site name servers=$(awk '/^nameserver/ {print $2}' "$(cat /var/lib/kubelet/config.yaml /etc/kubernetes/kubelet.conf.d/*.conf \
    | sed -n 's/^resolvConf: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' | tail -1)" | xargs)"
  echo "site image registry=$S1U_IMAGE_REGISTRY"
  echo "site gateway=$S1U_SITE_GATEWAY"
  echo "site time source=${S1U_SITE_TIME_SOURCE:-}"  # none declared: no variable at all (set -u)
  echo "body grippers=$(sed -n '/^gripper_version:/,/^[^ ]/ s/^  *\(left\|right\): */\1 /p' "$body" | xargs)"
  echo "body motors=$(sed -n 's/^motor_version: *\([^ ]*\).*/\1/p' "$body")"
  # What RLark's installer installed this node from (bootstrap/lib.sh node_install), as it left it on the host.
  echo "record installed from=$(cat /var/lib/rlark/bootstrap/tag 2>/dev/null).$(cat /etc/rlark/node-install 2>/dev/null)"
  # The robot's driver as the vendor's record on this host says: its release tag and commit.
  echo "record driver version=$(awk '/PROJECT_NAME: "astribot_driver_install"/ {f = 1} f && /PROJECT_LATEST_TAG/ {gsub(/"/, "", $2); t = $2}
    f && /PROJECT_GIT_HASH/ {gsub(/"/, "", $2); print t " (" $2 ")"; exit}' "$S1U_VENDOR_VERSION")"
  echo "record firmware=$(cat /sys/class/dmi/id/bios_version)"
  echo "record body serial=$(sed -n 's/^serial_number: *//p' "$body")"
  echo "record body parameters=$(sha256sum < "$body" | cut -c1-16)"
}

shares() {  # each unit whose CPU shares the profile sets, with them
  echo "user.slice $S1U_SESSION_CPU_SHARES"
  echo "system.slice $S1U_SYSTEM_CPU_SHARES"
  local unit; for unit in $S1U_VENDOR_UNITS; do echo "$unit.service $S1U_VENDOR_CPU_SHARES"; done
}

shares_of() {  # a unit's CPU shares, as systemd has them (its default is no number)
  systemctl show -p CPUShares --value "$1"
}

drop_ins() {  # the units install gave their CPUs: kubelet and its container runtime, running or not
  local path; for path in $UNITS/*.service.d/rlark-s1u-cpu.conf; do
    path=${path%.service.d/*}; echo "${path##*/}"
  done
}

host_cpus() {  # host_cpus move|check|reset: the CPUs the host's own threads run on (host_cpus.py)
  python3 "$HOST_CPUS" "$1" --host "$S1U_HOST_CPUS" --realtime "$S1U_VENDOR_REALTIME_CPUS" \
    --device "$S1U_SDK_CPUS,$S1U_DEVICE_CPUS" --kubernetes "$S1U_KUBERNETES_CPUS" \
    --driver "$S1U_VENDOR_DRIVER" --units "$(drop_ins)"
}

queueing() {  # the qdiscs that hold an interface's packets (a multiqueue root, mq, only spreads them over its queues)
  tc qdisc show dev "$1" | awk '$2 != "mq" {print $2}' | sort -u | xargs
}

precise_slices() {  # HRTICK or NO_HRTICK
  tr ' ' '\n' < $SCHEDULER/features | grep -x -e HRTICK -e NO_HRTICK
}

before() {  # before NAME VALUE: keeps the first value of NAME this boot
  mkdir -p "$BEFORE"
  [[ -e $BEFORE/$1 ]] || echo "$2" > "$BEFORE/$1"
}

orin_keys() {  # orin_keys check|place: each client account's known_hosts against the Orin's host keys (orin.py reads them)
  local account known wanted have
  wanted=$(sort "$STATE/orin_host_keys")
  for account in $S1U_ORIN_CLIENTS; do
    known=$(getent passwd "$account" | cut -d: -f6)/.ssh/known_hosts
    # Both fail where the account does not know the Orin yet (no known_hosts, or a line with its address and no key).
    have=$(ssh-keygen -F "$S1U_ORIN_IP_ADDRESS" -f "$known" 2> /dev/null | grep -v '^#' | awk '{print $2, $3}' | sort || true)
    [[ $have != "$wanted" ]] || continue
    if [[ $1 == check ]]; then echo "$account"; continue; fi
    install -d -m 700 -o "$account" -g "$account" "${known%/*}"
    if [[ -f $known ]]; then
      ssh-keygen -q -R "$S1U_ORIN_IP_ADDRESS" -f "$known" > /dev/null 2>&1 || true
      sed -i "/^${S1U_ORIN_IP_ADDRESS//./\\.}[ ,]/d" "$known"
    fi
    sed "s/^/$S1U_ORIN_IP_ADDRESS /" <<< "$wanted" >> "$known"
    chown "$account:$account" "$known"
    echo "the Orin's ssh host keys in $known"
  done
}

operator_keys() {  # operator_keys check|place|remove: people's keys (the node tuner's $STATE/operator_keys) as the account's
  local home lines
  home=$(getent passwd "$S1U_OPERATOR_ACCOUNT" | cut -d: -f6)
  lines=$(grep -h "$OPERATOR" "$home/.ssh/authorized_keys" 2>/dev/null | sort || true)
  if [[ $1 == check ]]; then [[ $lines == "$(sort "$STATE/operator_keys")" ]]; return; fi
  [[ $1 == remove || $lines != "$(sort "$STATE/operator_keys")" ]] || return 0
  install -d -m 700 -o "$S1U_OPERATOR_ACCOUNT" -g "$S1U_OPERATOR_ACCOUNT" "$home/.ssh"
  { grep -v "$OPERATOR" "$home/.ssh/authorized_keys" 2>/dev/null || true; [[ $1 == remove ]] || cat "$STATE/operator_keys"; } > "$home/.ssh/authorized_keys.rlark"
  chown "$S1U_OPERATOR_ACCOUNT:$S1U_OPERATOR_ACCOUNT" "$home/.ssh/authorized_keys.rlark"
  chmod 600 "$home/.ssh/authorized_keys.rlark"
  mv "$home/.ssh/authorized_keys.rlark" "$home/.ssh/authorized_keys"
  echo "people's ssh keys of $S1U_OPERATOR_ACCOUNT: $(grep -c "$OPERATOR" "$home/.ssh/authorized_keys" || true)"
}

ssh_keys() {  # what this x86 is known by, as JSON: the account people log in as, its host keys, its accounts' own keys
  source "$PROFILE"
  local account
  printf '{"account": "%s", "host": [%s], "clients": [%s]}\n' "$S1U_OPERATOR_ACCOUNT" \
    "$(cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub | sort | sed 's/.*/"&"/' | paste -sd,)" \
    "$(for account in $S1U_ORIN_CLIENTS; do cut -d' ' -f1,2 "$(getent passwd "$account" | cut -d: -f6)"/.ssh/id_*.pub 2>/dev/null; done | sort -u | sed 's/.*/"&"/' | paste -sd,)"
}

park() {
  source "$PROFILE"
  local name unit governor
  # Through the kernel's own defaults where apply never ran (nothing was kept, nothing is put back).
  if [[ -d $BEFORE ]]; then
    for governor in /sys/devices/system/cpu/cpu*/cpufreq/scaling_governor; do
      [[ ! -e $governor || ! -e $BEFORE/governor ]] || cat "$BEFORE/governor" > "$governor"
    done
    sysctl -q -w net.ipv4.ip_local_reserved_ports="$(cat "$BEFORE/ports")"
    for name in latency_ns min_granularity_ns wakeup_granularity_ns features; do
      cat "$BEFORE/$name" > "$SCHEDULER/$name"
    done
    while read -r unit _; do systemctl set-property --runtime "$unit" CPUShares=; done < <(shares)
    host_cpus reset
    rm -rf "$BEFORE"
  fi
  systemctl disable --quiet --now rlark-s1u-profile.service rlark-s1u-boot-report.service 2> /dev/null || true
}

up() {  # up host|kubelet: says why that restart cannot be made yet and returns 0, or says nothing and returns 1
  source "$PROFILE"
  exec 2> /dev/null  # what it says is the reason, and only that: a command's complaint is not one
  if driver_runs; then echo "$S1U_VENDOR_DRIVER runs"; return 0; fi
  [[ $1 == host ]] || return 1
  set +u; source /opt/ros/noetic/setup.bash; set -u  # ROS's setup reads variables it never set
  export ROS_MASTER_URI=http://$S1U_ROS_IP_ADDRESS:11311
  # The vendor's system monitor publishes a status code of module 12 while the motors are on (without the monitor
  # nothing powered them): the vendor's restart would cut their power.
  if timeout 5 rostopic echo -n1 /astribot_error_code/multi_error_code 2>/dev/null | grep -Eq '(^|[",])12[0-9]{6}'; then
    echo "its motors are powered"; return 0
  fi
  return 1
}

apply() {
  source "$PROFILE"
  local governor name
  # What the host has first this boot, for park.
  before governor "$(cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2> /dev/null)"
  before ports "$(sysctl -n net.ipv4.ip_local_reserved_ports)"
  for name in latency_ns min_granularity_ns wakeup_granularity_ns; do before $name "$(cat $SCHEDULER/$name)"; done
  before features "$(precise_slices)"
  # A host without frequency scaling (switched off in its firmware; a virtual machine) has no governor to set, which
  # status reports: the rest of what apply does is not the governor's to hold up.
  for governor in /sys/devices/system/cpu/cpu*/cpufreq/scaling_governor; do
    [[ ! -e $governor ]] || echo "$S1U_CPU_GOVERNOR" > "$governor"
  done
  # The ports the robot's own services listen on are in the kernel's range for outgoing connections
  # (32768-60999): one of those holding the port keeps the service from starting.
  sysctl -q -w net.ipv4.ip_local_reserved_ports="$S1U_LOCAL_PORTS"
  network
  local unit wanted moved
  while read -r unit wanted; do
    [[ $(shares_of "$unit") == "$wanted" ]] || systemctl set-property --runtime "$unit" CPUShares="$wanted"
  done < <(shares)
  moved=$(host_cpus move)
  [[ -z $moved ]] || echo "moved to their CPUs: $moved"
  stop_nomachine_updates
  [[ ! -s $STATE/orin_host_keys ]] || orin_keys place
  [[ ! -f $STATE/operator_keys ]] || operator_keys place
  echo "$S1U_SCHEDULER_PERIOD_NS" > $SCHEDULER/latency_ns
  echo "$S1U_SCHEDULER_SLICE_NS" > $SCHEDULER/min_granularity_ns
  echo "$S1U_SCHEDULER_WAKEUP_NS" > $SCHEDULER/wakeup_granularity_ns
  echo HRTICK > $SCHEDULER/features
}

stop_nomachine_updates() {
  # NoMachine's download of its own updates keeps a core of the host busy for days (nxrunner --update): the server
  # checks for none, and a download under way is stopped.
  if [[ -f $NOMACHINE_CONFIG ]] && ! grep -qx 'UpdateFrequency 0' "$NOMACHINE_CONFIG"; then
    sed -i '/^#\?UpdateFrequency /d' "$NOMACHINE_CONFIG"
    echo 'UpdateFrequency 0' >> "$NOMACHINE_CONFIG"
    echo "NoMachine checks for no updates"
  fi
  ! pkill -f '^/usr/NX/bin/nxrunner.bin --update' || echo "stopped NoMachine's update download"
}

robot_interface() {  # the interface on the robot's own network
  ip -4 -o addr show to "$S1U_ROS_IP_ADDRESS" | awk '{print $2}'
}

connection_of() {  # NetworkManager's connection of an interface
  nmcli -g GENERAL.CONNECTION device show "$1"
}

network() {
  # Everything but the robot's own network leaves through the Orin: the default route, in NetworkManager's
  # connection for the next boot and on the running host.
  local device
  device=$(robot_interface)
  [[ -n $device ]] || return 0
  if [[ -z $(ip -4 route show default via "$S1U_ORIN_IP_ADDRESS" dev "$device") ]]; then
    nmcli connection modify "$(connection_of "$device")" ipv4.gateway "$S1U_ORIN_IP_ADDRESS"
    ip route replace default via "$S1U_ORIN_IP_ADDRESS" dev "$device" proto static metric 100
    echo "default route via $S1U_ORIN_IP_ADDRESS on $device"
  fi
  keep_own_address "$device"
  # The episode stream and the inference requests leave here in one tunnel: fq_codel gives each inner flow its
  # turn (WireGuard keeps the inner packet's flow hash), so a request does not queue behind the stream.
  if [[ $(queueing "$device") != fq_codel ]]; then
    tc qdisc replace dev "$device" root fq_codel
    echo "fq_codel on $device"
  fi
}

keep_own_address() {
  # The interface holds the robot's own address, nothing else: what an earlier site left in the connection (addresses,
  # and routes with such an address as source, which the Orin does not forward under) is taken out of it, for the next
  # boot, and off the running host. RLark's own routes on the interface are not the connection's and stay.
  local device=$1 connection kept address route via
  connection=$(connection_of "$device")
  kept=$(nmcli -g ipv4.addresses,ipv4.routes connection show "$connection" | xargs)
  if [[ $kept != "$S1U_ROS_IP_ADDRESS/24" ]]; then
    while read -r route via _; do  # "198.19.0.0/24 192.168.0.11 0 src=198.19.31.251", as NetworkManager lists them
      [[ -z $route ]] || ip route del "$route" via "$via" dev "$device" proto static 2> /dev/null || true
    done < <(nmcli -g ipv4.routes connection show "$connection" | tr ',' '\n')
    nmcli connection modify "$connection" ipv4.addresses "$S1U_ROS_IP_ADDRESS/24" ipv4.routes ""
    echo "the connection $connection keeps $S1U_ROS_IP_ADDRESS/24 and no route (it kept: $kept)"
  fi
  for address in $(ip -4 -o addr show dev "$device" | awk '{print $4}'); do
    if [[ ${address%/*} != "$S1U_ROS_IP_ADDRESS" ]]; then
      ip addr del "$address" dev "$device"
      echo "address $address taken off $device"
    fi
  done
}

driver_runs() {
  pgrep -x "$S1U_VENDOR_DRIVER" > /dev/null
}

rule() {  # rule NAME ACTUAL EXPECTED [KUBELET]: status's $drift where it does not hold; KUBELET: until kubelet restarts
  if [[ $2 == "$3" ]]; then
    echo "ok     $1: ${2:-none}"
  else
    echo "${4:-DRIFT}  $1: ${2:-none} (profile: ${3:-none})"
    drift=1
  fi
}

status() {
  source "$PROFILE"
  local drift=0
  status_cpus
  status_network
  status_orin_addresses
  status_scheduler
  status_keys
  status_services
  status_kubelet
  status_disk
  status_notes
  return $drift
}

status_cpus() {
  rule "CPUs the vendor isolates (kernel command line)" "$(cat /sys/devices/system/cpu/isolated)" "$(ranges "$S1U_VENDOR_REALTIME_CPUS")"
  rule "systemd's CPUs (what it starts inherits them)" "$(allowed /proc/1)" "$(ranges "$S1U_HOST_CPUS")"
  rule "threads of the host not on their CPUs" "$(host_cpus check)" ""
  rule "governor of every CPU" \
    "$(cat /sys/devices/system/cpu/cpu*/cpufreq/scaling_governor | sort -u | xargs)" "$S1U_CPU_GOVERNOR"
}

status_network() {
  # The uplink: this host holds its address on the robot's network and no other, everything else leaves through
  # the Orin, which forwards it under its own address (s1u-orin-uplink.service there, kept by orin.py), whatever
  # address and uplink the Orin has.
  local device addresses kept
  device=$(robot_interface)
  addresses=$(ip -4 -o addr show dev "$device" | awk '{print $4}' | cut -d/ -f1 | xargs) || true
  kept=$(nmcli -g ipv4.addresses,ipv4.routes connection show "$(connection_of "$device")" | xargs) || true
  rule "addresses on the robot's interface $device" "$addresses" "$S1U_ROS_IP_ADDRESS"
  rule "what the connection of $device keeps for the next boot (addresses, routes)" "$kept" "$S1U_ROS_IP_ADDRESS/24"
  rule "queueing of $device's transmit queues" "$(queueing "$device")" fq_codel
  rule "default route" "$(ip -4 route show default | grep -o 'via [0-9.]*' | sort -u | xargs)" "via $S1U_ORIN_IP_ADDRESS"
  # As an image pull reaches it, with the source address the routes pick.
  rule "the site's registry answers this host (${S1U_IMAGE_REGISTRY%:*})" \
    "$(ping -c 1 -W 2 "${S1U_IMAGE_REGISTRY%:*}" > /dev/null 2>&1 && echo yes || echo no)" yes
}

status_orin_addresses() {
  # The Orin's uplink addresses as its container last read them (orin.py): the x86 holding one of them answers
  # for the Orin or is hidden by it.
  if [[ ! -f $STATE/orin_addresses ]]; then
    echo "note   addresses of the Orin's uplink: not read yet (the Orin's container)"
    return
  fi
  local own=${S1U_ROS_IP_ADDRESS%.*}
  rule "addresses of the Orin's uplink that this host holds too" \
    "$(comm -12 <(tr ' ' '\n' < $STATE/orin_addresses | sort) <(hostname -I | tr ' ' '\n' | sort) | xargs)" ""
  # All the uplink asks of a site: an address for the Orin that is not of the robot's own network (the Orin
  # could not tell the site from the robot), and a way from there to the Hubs, which the tunnel itself shows.
  rule "addresses of the Orin's uplink inside the robot's own network $own.0/24" \
    "$(tr ' ' '\n' < $STATE/orin_addresses | grep "^$own\." | xargs)" ""
}

status_scheduler() {
  local tunables
  tunables="$(cat $SCHEDULER/latency_ns) $(cat $SCHEDULER/min_granularity_ns) $(cat $SCHEDULER/wakeup_granularity_ns)" || true
  rule "fair scheduler: period, slice, wakeup lead (ns), precise slices" "$tunables $(precise_slices)" \
    "$S1U_SCHEDULER_PERIOD_NS $S1U_SCHEDULER_SLICE_NS $S1U_SCHEDULER_WAKEUP_NS HRTICK"
}

status_keys() {
  if [[ -s $STATE/orin_host_keys ]]; then
    rule "accounts that know the Orin by other ssh host keys than it has" "$(orin_keys check | xargs)" ""
  else
    echo "note   the Orin's ssh host keys: not read yet (the Orin's container)"
  fi
  if [[ -f $STATE/operator_keys ]]; then
    rule "people's ssh keys of $S1U_OPERATOR_ACCOUNT as RLark's SSH key page has them" "$(operator_keys check && echo same || echo other)" same
  fi
}

status_services() {
  local unit
  if [[ -f $NOMACHINE_CONFIG ]]; then
    rule "NoMachine's update checks and downloads" "$(grep -x 'UpdateFrequency [0-9]*' "$NOMACHINE_CONFIG" | xargs)$(
      pgrep -f '^/usr/NX/bin/nxrunner.bin --update' > /dev/null && echo ', downloading')" "UpdateFrequency 0"
  fi
  rule "local ports kept from outgoing connections" "$(sysctl -n net.ipv4.ip_local_reserved_ports)" "$S1U_LOCAL_PORTS"
  rule "CPU shares (login sessions, system services, the vendor's units)" \
    "$(while read -r unit _; do shares_of "$unit"; done < <(shares) | xargs)" "$(shares | cut -d' ' -f2 | xargs)"
}

status_kubelet() {
  local unit policy started="started before its configuration"
  for unit in $(kubernetes_units); do
    rule "$unit's affinity" "$(allowed "/proc/$(systemctl show -p MainPID --value $unit)")" "$S1U_KUBERNETES_CPUS" \
      "$([[ $unit != kubelet ]] || echo KUBELET)"
  done
  # kubelet reads its configuration when it starts: one written since holds only after a restart.
  policy=$(grep -o '"policyName":"[a-z]*"' $CPU_MANAGER_STATE | cut -d'"' -f4) || true
  ! started_with_its_configuration || started="started with its configuration"
  rule "kubelet's CPU manager" "$policy, $started" "static, started with its configuration" KUBELET
  rule "Pods' memory limit (MiB)" \
    "$(($(cat /sys/fs/cgroup/memory/kubepods.slice/memory.limit_in_bytes) / 1048576))" "$S1U_KUBERNETES_MEMORY_MIB" KUBELET
}

status_disk() {
  # Room on the disk, before kubelet removes images and evicts Pods for it: each filesystem of kubelet's state and
  # its container runtime's.
  local target free
  while read -r target free; do
    if ((free >= S1U_DISK_FREE_PERCENT)); then
      echo "ok     free space on $target: $free %"
    else
      echo "DRIFT  free space on $target: $free % (profile: at least $S1U_DISK_FREE_PERCENT %)"
      drift=1
    fi
  done < <(df --output=target,pcent /var/lib /var/lib/kubelet | tail -n +2 | sort -u | awk '{print $1, 100 - $2}')
}

status_notes() {  # what no rule can hold
  local pool clock
  # The SDK core is in the Pods' pool, so another Pod's thread is allowed there.
  echo "note   CPUs $S1U_SDK_CPUS (the SDK's) are in the Pods' pool: kept free by the host's threads' affinity and the device layer's own, not by kubelet"
  pool=$(grep -o '"defaultCpuSet":"[^"]*"' $CPU_MANAGER_STATE | cut -d'"' -f4) || true
  echo "note   the shared pool of Pods without exclusive CPUs: $pool (profile: $S1U_KUBERNETES_CPUS, kubelet keeps the reserved CPUs out)"
  # A robot cut off from the site keeps its device layer, whatever its clock's offset.
  clock=$(cat "$STATE/clock.json" 2>/dev/null || echo not measured)
  echo "note   clock against the site's time source ${S1U_SITE_TIME_SOURCE:-(none in the profile)}: $clock"
}

case "${1:-}" in
  install) install_profile "${2:-}" ;;
  apply) apply ;;
  park) park ;;
  kubelet) kubelet ;;
  status) status ;;
  uninstall) uninstall ;;
  facts) facts ;;
  ssh-keys) ssh_keys ;;
  up) up "${2:?host or kubelet}" ;;
  restart-kubelet)
    up kubelet && exit 1
    echo "restarting kubelet for its node profile"
    systemctl restart kubelet ;;
  reboot)
    up host && exit 1
    # The whole robot, as the vendor control centre's 重启 does (motors off, the Orin, then this x86): after a
    # restart of the x86 alone the Orin's nodes (the cameras) are unknown to the new ROS master. Without the
    # vendor's system monitor (a box whose vendor software is not up), the x86 alone.
    echo "restarting the robot for its node profile"
    # The vendor's service answers at once and checks nothing: whether the restart happened is the caller's to see
    # (node_tuner.py: the boot's identifier changes).
    if ! timeout 10 rosservice call /astribot_system_monitor/reboot_command "data: true"; then
      echo "the vendor's restart service did not answer: restarting the x86 alone"
      systemctl reboot
    fi ;;
  *) sed -n '2,17p' "$0" >&2; exit 2 ;;
esac
