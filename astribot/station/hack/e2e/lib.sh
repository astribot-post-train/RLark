# What the isolated runs share. Sourced; REPO is the repository's root.

# go_image IMAGE ROOT ENTRYPOINT USER DIRECTORY PACKAGE: the image of a Go program of the tree: PACKAGE of the
# module in DIRECTORY as ENTRYPOINT, beside whatever the directory ROOT holds already.
go_image() {
  local image=$1 root=$2 entrypoint=$3 user=$4 directory=$5 package=$6
  mkdir -p "$root$(dirname "$entrypoint")" "$root/tmp" && chmod 1777 "$root/tmp"
  (cd "$REPO/$directory" && GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$root$entrypoint" "$package")
  printf 'FROM scratch\nCOPY . /\nUSER %s\nENTRYPOINT ["%s"]\n' "$user" "$entrypoint" > "$root.Dockerfile"
  docker build -q -f "$root.Dockerfile" -t "$image" "$root" >/dev/null
}

# server_certificate DIRECTORY CA NAME [ADDRESS]: ca.crt of a new CA named CA, and NAME.crt and NAME.key, which it
# issues for NAME (and ADDRESS).
server_certificate() {
  mkdir -p "$1"
  (cd "$1"
   openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=$2" -keyout ca.key -out ca.crt 2>/dev/null
   openssl req -newkey rsa:2048 -nodes -subj "/CN=$3" -keyout "$3.key" -out "$3.csr" 2>/dev/null
   openssl x509 -req -in "$3.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 30 -out "$3.crt" \
     -extfile <(echo "subjectAltName=DNS:$3${4:+,IP:$4}") 2>/dev/null
   chmod 644 ./*.key)
}

# kind_config NODES: the configuration of a kind cluster of a control plane and NODES - 1 workers. /boot: kubeadm's
# system verification reads the kernel configuration, which a node container lacks.
kind_config() {
  local role=control-plane
  printf 'kind: Cluster\napiVersion: kind.x-k8s.io/v1alpha4\nnodes:\n'
  for _ in $(seq "$1"); do
    printf -- '- role: %s\n  extraMounts: [{hostPath: /boot, containerPath: /boot, readOnly: true}]\n' $role
    role=worker
  done
}

# own_kubelet_setting CONTAINER KUBECTL NODE: the kubelet of NODE, the machine CONTAINER, has a setting its cluster's
# has not, as a workstation's swap handling is; KUBECTL is the caller's command for the cluster.
own_kubelet_setting() {
  docker exec "$1" sh -c "sed -i '/^maxPods:/d' /var/lib/kubelet/config.yaml &&
    echo 'maxPods: 77' >> /var/lib/kubelet/config.yaml && systemctl restart kubelet"
  until [[ $($2 get node "$3" -o jsonpath='{.status.capacity.pods}') == 77 ]]; do sleep 1; done
}
