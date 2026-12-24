# What runs on the workstation outside Kubernetes, and its tunnel: when each was started, and as what.
started() { systemctl show "$1" -p ActiveEnterTimestamp --value; }
main_pid() { systemctl show "$1" -p MainPID --value; }
container=$(ctr -n desktop task ls | awk '/desktop/ {print $2}')
echo "process: pid $(main_pid desktop-process) started $(started desktop-process)"
echo "container: pid $(ctr -n desktop task ls | awk '/desktop/ {print $2, $3}') started $(ps -o lstart= -p "$container")"
echo "machine containerd: pid $(main_pid containerd) started $(started containerd)"
address=$(ip -4 -o addr show dev st-wg0 | awk '{print $4}')
key=$(sha256sum < /var/lib/station/wg/private.key | cut -c1-12)
echo "tunnel: $address ifindex $(cat /sys/class/net/st-wg0/ifindex) $key"
