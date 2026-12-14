#!/bin/sh
# upgrade.sh, PHASE=runtime, for a kubelet on a runtime other than
# containerd-fleet or the machine's containerd 2 (a machine's containerd 1.x, a
# hand-built robot node's containerd-robot): no live check says whether a node
# still runs on one. Sourced by upgrade.sh.

# runtime_beside: containerd-fleet set up beside the kubelet's runtime, with
# the registries that runtime trusts and the node's images.
runtime_beside() {
  old=$SOCKET old_ctr=$CTR
  old_unit=$(ps -o unit= -p "$pid" | sed 's/\.service$//')
  # What the old runtime's unit was given (a robot's CPU affinity) goes with
  # its successor, before containerd-fleet first starts.
  if [ -d "/etc/systemd/system/$old_unit.service.d" ]; then
    install -d /etc/systemd/system/containerd-fleet.service.d
    cp -a "/etc/systemd/system/$old_unit.service.d/." /etc/systemd/system/containerd-fleet.service.d/
  fi
  old_config=$(tr '\0' '\n' < "/proc/$pid/cmdline" | sed -n '/^--config$/{n;p}')
  old_hosts=$("/proc/$pid/exe" ${old_config:+--config "$old_config"} config dump | sed -n "s/^ *config_path = ['\"]\([^'\":]*\).*/\1/p" | head -1)
  # The registries the old runtime trusts (registry-trust wrote them), the
  # bundle's own entry kept; then the node's images, and the images of the
  # Kubernetes containers it runs now, so that nothing is pulled again.
  (own_runtime
   install -d /etc/containerd-fleet/certs.d
   [ -z "$old_hosts" ] || [ ! -d "$old_hosts" ] || cp -rn "$old_hosts"/. /etc/containerd-fleet/certs.d/
   registry; import_images "$B/images"
   [ ! -d "$B/images/control-plane" ] || import_images "$B/images/control-plane"
   # One at a time: an image whose content the old runtime no longer holds
   # whole (layers it discarded once unpacked) is pulled again instead.
   for ref in $("$old_ctr" -a "$old" -n k8s.io containers ls | awk 'NR > 1 {print $2}' | grep -v '^sha256:' | sort -u); do
     if "$old_ctr" -a "$old" -n k8s.io images export --platform linux/amd64 "$B/node-image.tar" "$ref" 2>/dev/null &&
       /opt/rlark/bin/ctr -a $fleet -n k8s.io images import --platform linux/amd64 "$B/node-image.tar" >/dev/null; then
       stamp "carried over: $ref"
     else
       stamp "not carried over (pulled again by the kubelet): $ref"
     fi
     rm -f "$B/node-image.tar"
   done)
  stamp "containerd-fleet $bundled set up beside $old_unit ($running), with the node's images"
}

# runtime_switch: 10 s after this phase ended a unit of the host stops the old
# runtime's Kubernetes containers (this phase's pod among them) and starts the
# kubelet on containerd-fleet, and puts it back if it is not healthy 2 min later
# ($WATCH/runtime-switch.log). The old runtime's unit is disabled unless it holds
# containers of its own or an active docker runs on it.
runtime_switch() {
  install -d "$WATCH"
  rm -f "$WATCH/runtime-switched"
  # The machine's own containers (docker's namespace moby, or any but
  # Kubernetes') keep their runtime running, and so does an active docker
  # whose unit wants or needs the old runtime's (its containerd.service),
  # whether it runs a container now or not. A runtime of its own beside
  # docker's (a robot's containerd-robot) is disabled.
  others=$("$old_ctr" -a "$old" namespaces ls -q | grep -v -x k8s.io | while read -r namespace; do
    [ -z "$("$old_ctr" -a "$old" -n "$namespace" containers ls -q)" ] || echo "$namespace"; done)
  disable=
  if [ -n "$others" ]; then
    retired="goes on for the containers of $(echo $others)"
  elif systemctl is-active --quiet docker &&
    systemctl show -p Wants,Requires,BindsTo --value docker | tr ' ' '\n' | grep -qx "$old_unit.service"; then
    retired="goes on for docker"
  else
    retired=disabled disable=yes
  fi
  systemctl reset-failed rlark-runtime-switch >/dev/null 2>&1 || true
  rm -f "$WATCH/runtime-switch.log"
  systemd-run --unit rlark-runtime-switch --on-active=10 --timer-property=AccuracySec=1 \
    --setenv="PATH=$PATH" --setenv="NODE=$node" --setenv="OLD=$old" --setenv="OLD_CTR=$old_ctr" \
    --setenv="OLD_UNIT=$old_unit" --setenv="FLEET=$fleet" --setenv="BUNDLED=$bundled" \
    --setenv="KEEP=$keep" --setenv="WATCH=$WATCH" --setenv="DISABLE=$disable" --setenv="RETIRED=$retired" \
    --property="StandardOutput=file:$WATCH/runtime-switch.log" --property=StandardError=inherit \
    /bin/sh "$B/runtime-switch.sh" >/dev/null
  stamp "the kubelet will run on containerd://$bundled: the switch starts in 10 s ($WATCH/runtime-switch.log)"
}
