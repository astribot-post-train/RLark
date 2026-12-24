h() { nsenter -t 1 -m -- /usr/bin/env "$@"; }
# A node without an SSH service gets one, listening only on the address ssh_config names (the Node's
# InternalIP), keys only. The file sorts first so it beats distro drop-ins (sshd keeps the first value). In the
# node's network namespace too: apt fetches packages.
install_sshd() {
  nsenter -t 1 -m -n -- /usr/bin/env sh -ec '
    mkdir -p /etc/ssh/sshd_config.d
    printf "ListenAddress %s\\nPasswordAuthentication no\\n" "$1" > /etc/ssh/sshd_config.d/00-rlark.conf
    [ -x /usr/sbin/sshd ] || { apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -qy openssh-server; }
    systemctl disable -q --now ssh.socket 2> /dev/null || true
    systemctl enable -q ssh
    systemctl restart ssh' - "$NODE_ADDRESS"
}
# Before the host keys are read: the installation makes them.
if [ "$SSHD" = install ]; then install_sshd; fi
present=""  # the accounts this node has
for name in $ACCOUNTS; do
  if h getent passwd "$name" > /dev/null; then present="$present $name"; fi
done
client_keys() {
  for name in $present; do
    home=$(h getent passwd "$name" | cut -d: -f6)
    h sh -c "cut -d' ' -f1,2 $home/.ssh/id_*.pub 2> /dev/null" || true
  done
}
# The lines on stdin as the elements of a JSON list.
elements() { sort -u | sed 's/.*/"&"/' | tr '\n' , | sed 's/,$//'; }
host=$(h sh -c "cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub" | elements)
clients=$(client_keys | elements)
set -- $present
keys=$(printf '{"account": "%s", "host": [%s], "clients": [%s]}' "${1:-}" "$host" "$clients")
# The annotation's value is a string, so the quotes of its JSON are escaped in the patch.
printf '{"metadata": {"annotations": {"rlark.io/ssh-keys": "%s"}}}\n' "$(echo "$keys" | sed 's/"/\\"/g')" > /shared/node.json
