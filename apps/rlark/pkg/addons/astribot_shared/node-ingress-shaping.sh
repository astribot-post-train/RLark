IFB=ifb-ingress EXEMPT_PREF=48 REDIRECT_PREF=49 EGRESS=e0:
h() { nsenter -t 1 -m -n -- /usr/bin/env "$@"; }
log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; }
device() {
  if [ -n "$INTERFACE" ]; then echo "$INTERFACE"; return; fi
  h ip -o route show default | awk '{for (i = 1; i < NF; i++) if ($i == "dev") { print $(i + 1); exit }}'
}
# cake at the rate on the root of $1 (handle $2), or htb with fq_codel at the same rate where the kernel has no
# sch_cake: the queue is ours either way, only the scheduling among flows is coarser.
limit() {
  h tc qdisc replace dev "$1" root handle "$2" cake bandwidth "$3" besteffort "$ISOLATION" $4 2>/tmp/cake.err && return
  log "cake was refused on this node ($(head -n 1 /tmp/cake.err)): $1 gets htb and fq_codel at $3 instead"
  h tc qdisc replace dev "$1" root handle "$2" htb default 1 &&
    h tc class replace dev "$1" parent "$2" classid "${2}1" htb rate "$3" ceil "$3" &&
    h tc qdisc replace dev "$1" parent "${2}1" fq_codel
}
shape() {
  h modprobe ifb numifbs=0 2>/dev/null
  h modprobe sch_cake 2>/dev/null
  { h ip link show "$IFB" >/dev/null 2>&1 || h ip link add "$IFB" type ifb; } && h ip link set "$IFB" up &&
    limit "$IFB" 1: "$INGRESS_RATE" ingress || return 1
  if [ -n "$EGRESS_RATE" ]; then limit "$1" "$EGRESS" "$EGRESS_RATE" "" || return 1; fi
  h tc qdisc show dev "$1" ingress | grep -q . || h tc qdisc add dev "$1" handle ffff: ingress || return 1
  h tc filter del dev "$1" ingress pref "$EXEMPT_PREF" 2>/dev/null
  for network in $(echo "$EXEMPT" | tr ',' ' '); do
    h tc filter add dev "$1" ingress pref "$EXEMPT_PREF" protocol ip u32 match ip src "$network" action ok || return 1
  done
  h tc filter del dev "$1" ingress pref "$REDIRECT_PREF" 2>/dev/null
  h tc filter add dev "$1" ingress pref "$REDIRECT_PREF" protocol all matchall action mirred egress redirect dev "$IFB"
}
shaped() {
  h ip link show "$IFB" 2>/dev/null | grep -q ',UP' &&
    h tc qdisc show dev "$IFB" root | grep -Eq "qdisc (cake|htb) 1: " &&
    h tc filter show dev "$1" ingress pref "$REDIRECT_PREF" | grep -q "Redirect to device $IFB" &&
    { [ -z "$EXEMPT" ] || h tc filter show dev "$1" ingress pref "$EXEMPT_PREF" | grep -q .; } &&
    { [ -z "$EGRESS_RATE" ] || h tc qdisc show dev "$1" root | grep -Eq "qdisc (cake|htb) $EGRESS "; }
}
# Everything shape put on $1 taken off again: the interface as the kernel had it.
unshape() {
  h tc filter del dev "$1" ingress pref "$REDIRECT_PREF" 2>/dev/null
  h tc filter del dev "$1" ingress pref "$EXEMPT_PREF" 2>/dev/null
  if h tc qdisc show dev "$1" ingress | grep -q "qdisc ingress ffff:" && ! h tc filter show dev "$1" ingress | grep -q .; then
    h tc qdisc del dev "$1" ingress
  fi
  h ip link del "$IFB" 2>/dev/null
  if [ -n "$EGRESS_RATE" ] && h tc qdisc show dev "$1" root | grep -Eq "qdisc (cake|htb) $EGRESS "; then
    h tc qdisc del dev "$1" root
  fi
  rm -f /tmp/shaped
  log "$1: shaping removed"
}
trap '[ -n "$dev" ] && unshape "$dev"; exit 0' TERM INT
dev="" first=1
while :; do
  now=$(device)
  if [ "$now" != "$dev" ]; then
    [ -n "$dev" ] && unshape "$dev"
    dev=$now first=1
  fi
  if [ -z "$dev" ]; then
    [ -n "$first" ] && log "no interface: no default route and none given"
    first=""
  elif [ -n "$first" ] || ! shaped "$dev"; then
    # Always once at the start: a Pod killed without its cleanup may have left another rate in place.
    [ -f /tmp/shaped ] && log "$dev: the shaping was removed or changed, putting it back"
    if shape "$dev"; then
      touch /tmp/shaped
      log "$dev: ingress at $INGRESS_RATE through $IFB${EGRESS_RATE:+, egress at $EGRESS_RATE} ($ISOLATION)${EXEMPT:+, $EXEMPT exempt}"
    else
      rm -f /tmp/shaped
      log "$dev: shaping failed, tried again in 10 s"
    fi
    first=""
  fi
  sleep 10 & wait $!
done
