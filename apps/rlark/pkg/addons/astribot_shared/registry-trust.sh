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
# What this node is asked for (a digest of the parameters); it holds once the files are written.
spec=$(printf '%s\n%s\n%s' "$HOSTS" "$MIRRORS" "$CA_CERT" | sha256sum | cut -c1-16)
state="applied $spec"
trust_hosts
echo "$state"
printf '{"metadata":{"annotations":{"rlark.io/registry-trust.spec":"%s","rlark.io/registry-trust.state":"%s"}}}\n' \
  "$spec" "$state" > /shared/node.json
