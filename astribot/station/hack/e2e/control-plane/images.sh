# The images of the run and Station API's stand-in. Sourced by control-plane.sh.

bundle() {
  local images=$D/images refs
  rm -rf "$images" "$D/manifests"; mkdir -p "$images/control-plane" "$D/manifests" "$D/bin"
  refs=$("$KUBE_DIR/$VERSION/kubeadm" config images list --kubernetes-version "$VERSION")
  docker save --platform linux/amd64 $(echo "$refs" | grep -E '/(kube-proxy|pause):') -o "$images/node.tar"
  docker save --platform linux/amd64 $(echo "$refs" | grep -v -E '/(kube-proxy|pause):') \
    quay.io/calico/kube-controllers:$CALICO_VERSION -o "$images/control-plane/control-plane.tar"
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
  go_image "$GATEWAY_IMAGE" "$D/programs/gateway" /station-gateway 0 astribot/station-gateway .
  # station-gateway as the bundle has it: the administrator's first tunnel on a machine without one.
  docker rm -f $P-extract >/dev/null 2>&1 || true
  docker create --name $P-extract "$INSTALLER" >/dev/null
  docker cp $P-extract:/bundle/bin/station-gateway "$D/bin/"
  docker rm $P-extract >/dev/null
}

# stub: Station API's stand-in (stationstub), with a certificate of the run's own CA.
stub() {
  mkdir -p "$D/stub/redeem" "$D/stub/answers" "$D/keys" "$D/storage"
  server_certificate "$D/pki" cpr-ca "$P-station-api"
  go_image $P/stationstub "$D/programs/stationstub" /stationstub 0 astribot/station ./hack/e2e/stationstub
  docker rm -f $P-station-api >/dev/null 2>&1 || true
  docker run -d --name $P-station-api --network kind --user "$(id -u)" -v "$D/pki:/pki:ro" -v "$D/stub:/data" $P/stationstub \
    --tls-cert-file=/pki/$P-station-api.crt --tls-key-file=/pki/$P-station-api.key --dir=/data >/dev/null
}
