IFB=ifb-ingress EXEMPT_PREF=48 REDIRECT_PREF=49 EGRESS=e0:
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
# The ifb device the ingress of the interface is redirected to: a queue can hold only what a device sends.
make_ingress_queue() {
  h modprobe ifb numifbs=0 2>/dev/null
  h modprobe sch_cake 2>/dev/null
  h ip link show "$IFB" >/dev/null 2>&1 || h ip link add "$IFB" type ifb || return 1
  h ip link set "$IFB" up || return 1
  limit "$IFB" 1: "$INGRESS_RATE" ingress
}
exempt_networks() {
  h tc filter del dev "$1" ingress pref "$EXEMPT_PREF" 2>/dev/null
  for network in $(echo "$EXEMPT" | tr ',' ' '); do
    h tc filter add dev "$1" ingress pref "$EXEMPT_PREF" protocol ip u32 match ip src "$network" action ok || return 1
  done
}
redirect_ingress() {
  h tc filter del dev "$1" ingress pref "$REDIRECT_PREF" 2>/dev/null
  h tc filter add dev "$1" ingress pref "$REDIRECT_PREF" protocol all matchall action mirred egress redirect dev "$IFB"
}
shape() {
  make_ingress_queue || return 1
  if [ -n "$EGRESS_RATE" ]; then limit "$1" "$EGRESS" "$EGRESS_RATE" "" || return 1; fi
  h tc qdisc show dev "$1" ingress | grep -q . || h tc qdisc add dev "$1" handle ffff: ingress || return 1
  exempt_networks "$1" && redirect_ingress "$1"
}
# limited DEVICE HANDLE: whether the queue limit made is still there.
limited() { h tc qdisc show dev "$1" root | grep -Eq "qdisc (cake|htb) $2 "; }
shaped() {
  h ip link show "$IFB" 2>/dev/null | grep -q ',UP' || return 1
  limited "$IFB" 1: || return 1
  h tc filter show dev "$1" ingress pref "$REDIRECT_PREF" | grep -q "Redirect to device $IFB" || return 1
  [ -z "$EXEMPT" ] || h tc filter show dev "$1" ingress pref "$EXEMPT_PREF" | grep -q . || return 1
  [ -z "$EGRESS_RATE" ] || limited "$1" "$EGRESS"
}
# The ingress qdisc of $1, unless filters of others are on it.
remove_ingress_qdisc() {
  h tc qdisc show dev "$1" ingress | grep -q "qdisc ingress ffff:" || return
  h tc filter show dev "$1" ingress | grep -q . || h tc qdisc del dev "$1" ingress
}
# Everything shape put on $1 taken off again: the interface as the kernel had it.
unshape() {
  h tc filter del dev "$1" ingress pref "$REDIRECT_PREF" 2>/dev/null
  h tc filter del dev "$1" ingress pref "$EXEMPT_PREF" 2>/dev/null
  remove_ingress_qdisc "$1"
  h ip link del "$IFB" 2>/dev/null
  if [ -n "$EGRESS_RATE" ] && limited "$1" "$EGRESS"; then h tc qdisc del dev "$1" root; fi
  rm -f /tmp/shaped
  log "$1: shaping removed"
}
put_shaping_on() {
  [ -f /tmp/shaped ] && log "$1: the shaping was removed or changed, putting it back"
  if shape "$1"; then
    touch /tmp/shaped
    log "$1: ingress at $INGRESS_RATE through $IFB${EGRESS_RATE:+, egress at $EGRESS_RATE} ($ISOLATION)${EXEMPT:+, $EXEMPT exempt}"
  else
    rm -f /tmp/shaped
    log "$1: shaping failed, tried again in 10 s"
  fi
}
# The interface to shape, $dev: when it changes, the one before is let go.
follow_interface() {
  now=$(device)
  [ "$now" != "$dev" ] || return 0
  [ -z "$dev" ] || unshape "$dev"
  dev=$now handled=false
}
trap '[ -n "$dev" ] && unshape "$dev"; exit 0' TERM INT
dev="" handled=false
while :; do
  follow_interface
  if [ -z "$dev" ]; then
    $handled || log "no interface: no default route and none given"
  # Always once at the start: a Pod killed without its cleanup may have left another rate in place.
  elif ! $handled || ! shaped "$dev"; then
    put_shaping_on "$dev"
  fi
  handled=true
  sleep 10 & wait $!
done
