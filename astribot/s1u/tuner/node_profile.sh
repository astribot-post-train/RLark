#!/usr/bin/env bash
# The S1U robot x86 follows its node profile (node_profile.env), as root in the host's namespaces, run by the node
# tuner (node_tuner.py) of the Addon s1u-robot. One profile for every S1U x86: nothing here names a robot.
#   install             the host's files (kubelet's and its runtime's drop-ins, kubelet's CPU manager and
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
LIBRARY=/usr/local/lib/rlark-s1u  # what only status, facts and ssh-keys source: apply, park and kubelet need SELF alone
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
      "$BOOT_REPORT" "$HOST_CPUS" "$LIBRARY"/*.sh "$SELF" $CPU_MANAGER_STATE.profile \
      /etc/sysctl.d/90-rlark-s1u.conf /etc/systemd/system.conf.d/rlark-s1u.conf $UNITS/*.slice.d/rlark-s1u-cpu.conf; do
    [[ -f $path ]] || continue
    install -D -m 600 "$path" "$BACKUP$path"
    rm "$path"
    changed+=("$path")
  done
  rmdir --ignore-fail-on-non-empty /etc/rlark/s1u "$LIBRARY" $UNITS/*.service.d $UNITS/*.slice.d 2>/dev/null || true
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
  # The installed helper may be another version's: a new image applies before it installs while the API server is away.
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
  local keys wanted="" placed
  keys=$(getent passwd "$S1U_OPERATOR_ACCOUNT" | cut -d: -f6)/.ssh/authorized_keys
  [[ $1 == remove ]] || wanted=$(sort "$STATE/operator_keys")
  placed=$(grep -h "$OPERATOR" "$keys" 2>/dev/null | sort || true)
  if [[ $1 == check ]]; then [[ $placed == "$wanted" ]]; return; fi
  [[ $1 == remove || $placed != "$wanted" ]] || return 0
  install -d -m 700 -o "$S1U_OPERATOR_ACCOUNT" -g "$S1U_OPERATOR_ACCOUNT" "${keys%/*}"
  {
    grep -v "$OPERATOR" "$keys" 2>/dev/null || true
    [[ $1 == remove ]] || cat "$STATE/operator_keys"
  } > "$keys.rlark"
  chown "$S1U_OPERATOR_ACCOUNT:$S1U_OPERATOR_ACCOUNT" "$keys.rlark"
  chmod 600 "$keys.rlark"
  mv "$keys.rlark" "$keys"
  echo "people's ssh keys of $S1U_OPERATOR_ACCOUNT: $(grep -c "$OPERATOR" "$keys" || true)"
}

park() {
  source "$PROFILE"
  local name unit governor
  if [[ -d $BEFORE ]]; then  # else apply never ran: nothing to put back
    for governor in /sys/devices/system/cpu/cpu*/cpufreq/scaling_governor; do
      [[ ! -e $governor ]] || cat "$BEFORE/governor" > "$governor"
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
} 2> /dev/null  # what it says is the reason, and only that: a command's complaint is not one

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

restart_kubelet() {
  if up kubelet; then exit 1; fi
  echo "restarting kubelet for its node profile"
  systemctl restart kubelet
}

restart_robot() {
  # The whole robot, as the vendor control centre's 重启 does (motors off, the Orin, then this x86): after a restart of
  # the x86 alone the Orin's nodes (the cameras) are unknown to the new ROS master. Without the vendor's system monitor
  # (a box whose vendor software is not up), the x86 alone.
  if up host; then exit 1; fi
  echo "restarting the robot for its node profile"
  # The vendor's service answers at once and checks nothing: whether the restart happened is the caller's to see
  # (maintenance.py: the boot's identifier changes).
  if ! timeout 10 rosservice call /astribot_system_monitor/reboot_command "data: true"; then
    echo "the vendor's restart service did not answer: restarting the x86 alone"
    systemctl reboot
  fi
}

case "${1:-}" in
  install) install_profile ;;
  apply) apply ;;
  park) park ;;
  kubelet) kubelet ;;
  status) source "$LIBRARY/node_status.sh"; status ;;
  uninstall) uninstall ;;
  facts) source "$LIBRARY/node_facts.sh"; facts ;;
  ssh-keys) source "$LIBRARY/node_facts.sh"; ssh_keys ;;
  up) up "${2:?host or kubelet}" ;;
  restart-kubelet) restart_kubelet ;;
  reboot) restart_robot ;;
  *) sed -n '2,17p' "$0" >&2; exit 2 ;;
esac
