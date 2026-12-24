certs=$(sed -n "s/^ *config_path *= *[\"']\([^\"':]*\).*/\1/p" "$config" 2>/dev/null | grep . | head -n 1 || true)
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
# containerd 2.x pulls through its transfer service, which takes the registry config_path as one directory: a
# list there ('a:b', the 2.x default config) leaves certs.d unread. Such a config keeps its first directory and
# the runtime restarts once; running containers are not affected. Any other config is left alone.
single_config_path() {
  old=$(sed -n "s/^ *config_path *= *[\"']\([^\"']*:[^\"']*\)[\"'].*/\1/p" "$config" 2>/dev/null | head -n 1)
  if [ -z "$old" ] || ! grep -q "^ *use_local_image_pull *= *false" "$config"; then return 0; fi
  stamp=$(date -u +%Y%m%dT%H%M%SZ)
  if [ "$ROBOT" = true ]; then
    # A robot's runtime restarts only while no Station holds its device layer. That check does not exist yet,
    # so the change waits here.
    note="$stamp: registry config_path '$old' needs '$certs'; deferred on a robot node"
    state="deferred $spec: containerd config_path waits for a robot restart window"
  else
    backup=$config.registry-trust.$stamp
    cp -p "$config" "$backup"
    sed -i "s#^\( *config_path *= *[\"']\)$old#\1$certs#" "$config"
    nsenter -t 1 -m -u -i -n -p -- systemctl restart "$runtime" ||
      { cp -p "$backup" "$config"; echo "cannot restart $runtime; its config is restored"; exit 1; }
    note="$stamp: registry config_path '$old' -> '$certs', $runtime restarted; was ${backup#/host}"
  fi
  echo "$note"
}
# What this node is asked for (a digest of the parameters) and whether it holds.
spec=$(printf '%s\n%s\n%s' "$HOSTS" "$MIRRORS" "$CA_CERT" | sha256sum | cut -c1-16)
state="applied $spec"
note=""  # what was done to the runtime's config, or waits
trust_hosts
single_config_path
echo "$state"
printf '{"metadata":{"annotations":{"rlark.io/registry-trust.spec":"%s","rlark.io/registry-trust.state":"%s"%s}}}\n' \
  "$spec" "$state" "${note:+,\"rlark.io/registry-trust-containerd\":\"$note\"}" > /shared/node.json
