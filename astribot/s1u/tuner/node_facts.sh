# shellcheck shell=bash
# What this host is: node_profile.sh's facts and ssh-keys, which source this file. Nothing here changes the host.

facts() {
  # For the node's specification (node_spec.py): "<scope> <name>=<value>" lines. model: the same on every S1U; site: on
  # every robot of a site; body: of a body type; record: one node's own, in no fingerprint.
  source "$PROFILE"
  local runtime pid config kubelet
  runtime=$(kubernetes_units | cut -d' ' -f2)
  pid=$(systemctl show -p MainPID --value "$runtime")
  kubelet=$(systemctl show -p MainPID --value kubelet)
  config=$(arguments_of "$pid" | grep -A1 -x -- --config | tail -1)
  facts_machine
  facts_runtime "$pid" "$config"
  facts_kubelet "$kubelet"
  facts_site "$config"
  facts_body "$S1U_VENDOR_BODY_PARAMETERS"
}

digest() {  # of stdin
  sha256sum | cut -c1-16
}

arguments_of() {  # each argument of a process but its name, on a line
  tr '\0' '\n' < "/proc/$1/cmdline" | tail -n +2
}

facts_machine() {
  local processor memory
  processor=$(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2 | xargs)
  memory=$(awk '/^MemTotal:/ {print int($2 / 1048576 + 0.5)}' /proc/meminfo)
  echo "model os=$(. /etc/os-release; echo "$ID $VERSION_ID")"
  echo "model kernel=$(uname -r)"
  echo "model machine=$(cat /sys/class/dmi/id/product_name), $processor, $(nproc --all) CPUs, $memory GiB"
  echo "model vendor software=$(digest < "$S1U_VENDOR_VERSION")"
  echo "model kernel isolation=$(tr ' ' '\n' < /proc/cmdline \
    | grep -E '^(isolcpus|rcu_nocbs|systemd.unified_cgroup_hierarchy)=' | xargs)"
  echo "model node profile=$(cat "$PROFILE" "$KUBELET_CONFIG" | digest)"
  echo "record firmware=$(cat /sys/class/dmi/id/bios_version)"
  # What RLark's installer installed this node from (bootstrap/lib-own-node.sh node_install), as it left it on the host.
  echo "record installed from=$(cat /var/lib/rlark/bootstrap/tag 2>/dev/null).$(
    cat /etc/rlark/node-install 2>/dev/null)"
}

facts_runtime() {  # facts_runtime PID CONFIGURATION: of the container runtime
  echo "model container runtime version=$("/proc/$1/exe" --version | awk '{print $3}' | sed 's/^v//')"
  echo "model container runtime=$(readlink "/proc/$1/exe") $(arguments_of "$1" | xargs)"
  echo "model container runtime configuration=$(digest < "$2")"
  echo "model registry credentials on the node=$(registry_credentials "$2" /var/lib/kubelet/config.json)"
}

registry_credentials() {  # registry_credentials RUNTIME_CONFIGURATION KUBELET_CREDENTIALS: present | none
  # A credential is a value: a key of containerd's registry configuration given one (its empty section header
  # [...registry.auths] is none), or kubelet's own file.
  if grep -qiE '^\s*(auth|username|password|identitytoken)\s*=' "$1" || [[ -e $2 ]]; then
    echo present
  else
    echo none
  fi
}

facts_kubelet() {  # facts_kubelet PID
  echo "model kubelet=$("/proc/$1/exe" --version | awk '{print $2}') $(readlink "/proc/$1/exe")"
  # Its arguments but the ones that are this node's: its name, its address, the labels it registers with.
  echo "model kubelet arguments=$(arguments_of "$1" \
    | grep -v -e '^--node-ip=' -e '^--hostname-override=' -e '^--node-labels=' | xargs)"
}

resolver_file() {
  # The file kubelet gives its Pods' resolver from: its configuration file, or a later fragment of its directory
  # (RLark's installer sets it there).
  cat /var/lib/kubelet/config.yaml /etc/kubernetes/kubelet.conf.d/*.conf \
    | sed -n 's/^resolvConf: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' | tail -1
}

facts_site() {  # facts_site CONFIGURATION: the container runtime's
  echo "site trusted registries=$(ls "$(dirname "$1")/certs.d" 2>/dev/null | xargs)"
  echo "site name servers=$(awk '/^nameserver/ {print $2}' "$(resolver_file)" | xargs)"
  echo "site image registry=$S1U_IMAGE_REGISTRY"
  echo "site gateway=$S1U_SITE_GATEWAY"
  echo "site time source=${S1U_SITE_TIME_SOURCE:-}"  # none declared: no variable at all (set -u)
}

driver_version() {  # the robot's driver as the vendor's record on this host says: its release tag and commit
  awk '/PROJECT_NAME: "astribot_driver_install"/ {ours = 1}
    ours && /PROJECT_LATEST_TAG/ {gsub(/"/, "", $2); tag = $2}
    ours && /PROJECT_GIT_HASH/ {gsub(/"/, "", $2); print tag " (" $2 ")"; exit}' "$S1U_VENDOR_VERSION"
}

facts_body() {  # facts_body PARAMETERS: the vendor's file of the body
  echo "body grippers=$(sed -n '/^gripper_version:/,/^[^ ]/ s/^  *\(left\|right\): */\1 /p' "$1" | xargs)"
  echo "body motors=$(sed -n 's/^motor_version: *\([^ ]*\).*/\1/p' "$1")"
  echo "record driver version=$(driver_version)"
  echo "record body serial=$(sed -n 's/^serial_number: *//p' "$1")"
  echo "record body parameters=$(digest < "$1")"
}

ssh_keys() {  # what this x86 is known by, as JSON: the account people log in as, its host keys, its accounts' own keys
  source "$PROFILE"
  printf '{"account": "%s", "host": [%s], "clients": [%s]}\n' "$S1U_OPERATOR_ACCOUNT" \
    "$(cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub | json_strings)" "$(client_keys | json_strings)"
}

client_keys() {
  local account home
  for account in $S1U_ORIN_CLIENTS; do
    home=$(getent passwd "$account" | cut -d: -f6)
    cut -d' ' -f1,2 "$home"/.ssh/id_*.pub 2>/dev/null
  done
}

json_strings() {  # the lines of stdin, sorted, as the elements of a JSON array
  sort -u | sed 's/.*/"&"/' | paste -sd,
}
