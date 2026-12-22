# The images of the run and Station API's stand-in. Sourced by control-plane.sh.

# program_image IMAGE NAME DIRECTORY PACKAGE: a Go program of the tree as an image of its own.
program_image() {
  local w; w=$(mktemp -d)
  (cd "$REPO/$3" && GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$w/$2" "$4")
  printf 'FROM scratch\nCOPY %s /%s\nENTRYPOINT ["/%s"]\n' "$2" "$2" "$2" > "$w/Dockerfile"
  docker build -q -t "$1" "$w" >/dev/null
  rm -rf "$w"
}

bundle() {
  local images=$D/images refs
  rm -rf "$images" "$D/manifests"; mkdir -p "$images/control-plane" "$D/manifests" "$D/bin"
  refs=$("$KUBE_DIR/$VERSION/kubeadm" config images list --kubernetes-version "$VERSION")
  docker save --platform linux/amd64 $(echo "$refs" | grep -E '/(kube-proxy|pause):') -o "$images/node.tar"
  docker save --platform linux/amd64 $(echo "$refs" | grep -v -E '/(kube-proxy|pause):') quay.io/calico/kube-controllers:$CALICO_VERSION -o "$images/control-plane/control-plane.tar"
  docker save --platform linux/amd64 quay.io/calico/node:$CALICO_VERSION quay.io/calico/cni:$CALICO_VERSION -o "$images/calico.tar"
  echo "$refs" | grep '/pause:' > "$images/pause.ref"
  cp "$CALICO" "$D/manifests/calico.yaml"
  # What a site adds to every cluster it makes goes in after the CNI; here a mark that it did.
  cat > "$D/manifests/site.yaml" <<'MARK'
apiVersion: v1
kind: ConfigMap
metadata: {name: site-manifest-applied, namespace: kube-system}
data: {by: "the bundle"}
MARK
  KUBE_BIN=$KUBE_DIR/$VERSION CONTAINERD_BIN=$CONTAINERD_BIN CNI_BIN=${CNI_BIN:-/opt/cni/bin} IMAGES=$images MANIFESTS=$D/manifests \
    "$REPO/astribot/station/bootstrap/build.sh" "$INSTALLER" "$D/installer.tar"
  program_image "$GATEWAY_IMAGE" station-gateway astribot/station-gateway .
  # station-gateway as the bundle has it: the administrator's first tunnel on a machine without one.
  docker rm -f $P-extract >/dev/null 2>&1 || true
  docker create --name $P-extract "$INSTALLER" >/dev/null
  docker cp $P-extract:/bundle/bin/station-gateway "$D/bin/"
  docker rm $P-extract >/dev/null
}

# stub: Station API's stand-in (stationstub), with a certificate of the run's own CA.
stub() {
  mkdir -p "$D/pki" "$D/stub/redeem" "$D/stub/answers" "$D/keys" "$D/storage"
  (cd "$D/pki"
   openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=cpr-ca" -keyout ca.key -out ca.crt 2>/dev/null
   openssl req -newkey rsa:2048 -nodes -subj "/CN=$P-station-api" -keyout api.key -out api.csr 2>/dev/null
   openssl x509 -req -in api.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 30 -out api.crt -extfile <(echo "subjectAltName=DNS:$P-station-api") 2>/dev/null
   chmod 644 ./*.key)
  program_image $P/stationstub stationstub astribot/station ./hack/e2e/stationstub
  docker rm -f $P-station-api >/dev/null 2>&1 || true
  docker run -d --name $P-station-api --network kind --user "$(id -u)" -v "$D/pki:/pki:ro" -v "$D/stub:/data" $P/stationstub \
    --tls-cert-file=/pki/api.crt --tls-key-file=/pki/api.key --dir=/data >/dev/null
}
