certs=$(sed -n "s/^ *config_path *= *[\"']\([^\"':]*\).*/\1/p" "$config" 2>/dev/null | grep . | head -n 1)
certs=${certs:-/etc/$runtime/certs.d}
# hosts_toml HOST: how containerd pulls from HOST. ca is relative to the file's directory: the same file holds
# for any runtime's certs.d, so the installer can lay down exactly these bytes before the node joins.
hosts_toml() {
  printf 'server = "https://%s"\n' "$1"
  for mirror in $(echo "$MIRRORS" | tr ',' ' '); do
    printf '\n[host."%s"]\n  capabilities = ["pull", "resolve"]\n' "$mirror"
  done
  printf '\n[host."https://%s"]\n  capabilities = ["pull", "resolve"]\n  ca = "ca.crt"\n' "$1"
}
trust_hosts() {
  for host in $(echo "$HOSTS" | tr ',' ' '); do
    mkdir -p "/host$certs/$host"
    printf '%s\n' "$CA_CERT" > "/host$certs/$host/ca.crt"
    hosts_toml "$host" > "/host$certs/$host/hosts.toml"
    echo "trusted $host in $certs"
  done
}
# containerd 2.x pulls through its transfer service, which takes the registry config_path as one directory: a list there
# ('a:b', the 2.x default config) leaves certs.d unread. A machine that kept its own runtime can have one: the config
# keeps the first directory and the runtime restarts once; running containers are not affected. containerd-fleet, which
# every robot runs, has one directory from the installer, and is never restarted under a robot's device layer.
single_config_path() {
  [ "$runtime" != containerd-fleet ] || return 0
  list=$(sed -n "s/^ *config_path *= *[\"']\([^\"']*:[^\"']*\)[\"'].*/\1/p" "$config" 2>/dev/null | head -n 1)
  if [ -z "$list" ] || ! grep -q "^ *use_local_image_pull *= *false" "$config"; then return 0; fi
  back_up_config registry-trust
  sed -i "s#^\( *config_path *= *[\"']\)$list#\1$certs#" "$config"
  restart_runtime
  note="$stamp: registry config_path '$list' -> '$certs', $runtime restarted; was ${backup#/host}"
  echo "$note"
  echo "    rlark.io/registry-trust-containerd: \"$note\"" >> /shared/node.yaml
}
# What this node is asked for (a digest of the parameters), said to hold once it does.
spec=$(printf '%s\n%s\n%s' "$HOSTS" "$MIRRORS" "$CA_CERT" | sha256sum | cut -c1-16)
trust_hosts
cat > /shared/node.yaml <<PATCH
metadata:
  annotations:
    rlark.io/registry-trust.spec: "$spec"
    rlark.io/registry-trust.state: applied $spec
PATCH
single_config_path
echo "applied $spec"
