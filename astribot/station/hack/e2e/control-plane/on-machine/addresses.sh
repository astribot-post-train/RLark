# Where what makes this machine a control plane holds an address of the machine's own network (HOLDS, a line each),
# and what its certificates, kubeconfigs and static pods say.
pki=/etc/kubernetes/pki
names() { openssl x509 -in "$1" -noout -ext subjectAltName 2>/dev/null; }
own_addresses() {
  ip -4 -o addr show |
    awk '$2 != "lo" && $2 != "st-wg0" && $2 != "tunl0" && $2 !~ /^cali/ {print $4}' | cut -d/ -f1
}
for address in $(own_addresses); do
  grep -r -l -w -F "$address" /etc/kubernetes /var/lib/kubelet/kubeadm-flags.env /var/lib/kubelet/config.yaml 2>/dev/null |
    sed "s/^/HOLDS $address: /"
  for certificate in $pki/*.crt $pki/etcd/*.crt; do
    names "$certificate" | grep -q -w -F "$address" && echo "HOLDS $address: $certificate"
  done
done
for name in apiserver etcd/server etcd/peer; do
  echo "$name: $(names "$pki/$name.crt" | tail -1 | tr -s ' ')"
done
for certificate in $pki/*.crt $pki/etcd/*.crt; do
  echo "$(openssl x509 -in "$certificate" -noout -fingerprint -sha256 | cut -d= -f2 | cut -c1-23) $certificate"
done
grep -h 'server:' /etc/kubernetes/*.conf | sort | uniq -c
grep -h -E 'advertise|listen-(client|peer)|initial-cluster=' \
  /etc/kubernetes/manifests/etcd.yaml /etc/kubernetes/manifests/kube-apiserver.yaml
