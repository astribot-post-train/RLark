# shellcheck shell=bash
# node_profile.sh's status, which sources this file: each rule of the profile against the running host. Nothing here
# changes the host.

rule() {  # rule NAME ACTUAL EXPECTED [KUBELET]: status's $drift where it does not hold; KUBELET: until kubelet restarts
  if [[ $2 == "$3" ]]; then
    echo "ok     $1: ${2:-none}"
  else
    echo "${4:-DRIFT}  $1: ${2:-none} (profile: ${3:-none})"
    drift=1
  fi
}

allowed() {  # the CPUs a thread may run on: allowed /proc/PID or /proc/PID/task/TID
  awk '/^Cpus_allowed_list:/ {print $2}' "$1/status" 2>/dev/null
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
  rule "CPUs the vendor isolates (kernel command line)" \
    "$(cat /sys/devices/system/cpu/isolated)" "$(ranges "$S1U_VENDOR_REALTIME_CPUS")"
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
  rule "default route" \
    "$(ip -4 route show default | grep -o 'via [0-9.]*' | sort -u | xargs)" "via $S1U_ORIN_IP_ADDRESS"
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
  tunables=$(cat $SCHEDULER/{latency,min_granularity,wakeup_granularity}_ns | xargs) || true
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
    rule "people's ssh keys of $S1U_OPERATOR_ACCOUNT as RLark's SSH key page has them" \
      "$(operator_keys check && echo same || echo other)" same
  fi
}

status_services() {
  local unit updates held
  if [[ -f $NOMACHINE_CONFIG ]]; then
    updates=$(grep -x 'UpdateFrequency [0-9]*' "$NOMACHINE_CONFIG" | xargs) || true
    ! pgrep -f '^/usr/NX/bin/nxrunner.bin --update' > /dev/null || updates+=", downloading"
    rule "NoMachine's update checks and downloads" "$updates" "UpdateFrequency 0"
  fi
  rule "local ports kept from outgoing connections" "$(sysctl -n net.ipv4.ip_local_reserved_ports)" "$S1U_LOCAL_PORTS"
  held=$(while read -r unit _; do shares_of "$unit"; done < <(shares) | xargs) || true
  rule "CPU shares (login sessions, system services, the vendor's units)" "$held" "$(shares | cut -d' ' -f2 | xargs)"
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
    "$(($(cat /sys/fs/cgroup/memory/kubepods.slice/memory.limit_in_bytes) / 1048576))" \
    "$S1U_KUBERNETES_MEMORY_MIB" KUBELET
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
  echo "note   CPUs $S1U_SDK_CPUS (the SDK's) are in the Pods' pool: kept free by the host's threads' affinity" \
    "and the device layer's own, not by kubelet"
  pool=$(grep -o '"defaultCpuSet":"[^"]*"' $CPU_MANAGER_STATE | cut -d'"' -f4) || true
  echo "note   the shared pool of Pods without exclusive CPUs: $pool (profile: $S1U_KUBERNETES_CPUS," \
    "kubelet keeps the reserved CPUs out)"
  # A robot cut off from the site keeps its device layer, whatever its clock's offset.
  clock=$(cat "$STATE/clock.json" 2>/dev/null || echo not measured)
  echo "note   clock against the site's time source ${S1U_SITE_TIME_SOURCE:-(none in the profile)}: $clock"
}
