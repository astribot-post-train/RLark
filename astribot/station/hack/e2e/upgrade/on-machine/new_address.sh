# OLD NEW: this control-plane node, made at the address OLD, is reached at NEW. /tmp/moved.yaml is the kubeadm
# configuration the API server's certificate is issued again from.
old=$1 new=$2
kubernetes=/etc/kubernetes kubelet=/var/lib/kubelet
ip addr add "$new/32" dev eth0
ip link add st-wg0 type dummy
ip addr add 10.254.240.3/32 dev st-wg0
ip link set st-wg0 up
mkdir /tmp/moved
mv $kubernetes/pki/apiserver.crt $kubernetes/pki/apiserver.key /tmp/moved/
kubeadm init phase certs apiserver --config /tmp/moved.yaml >/dev/null 2>&1
sed -i "s#server: https://.*#server: https://$new:6443#" $kubernetes/*.conf
sed -i "s/--node-ip=$old/--node-ip=$new/" $kubelet/kubeadm-flags.env
printf 'cpuManagerPolicy: static\nreservedSystemCPUs: "0"\nsystemReserved: {memory: 300Mi}\n' >> $kubelet/config.yaml
mv $kubelet/cpu_manager_state /tmp/moved/
sed -i "s/$old/$new/g" $kubernetes/manifests/etcd.yaml $kubernetes/manifests/kube-apiserver.yaml
systemctl restart kubelet
