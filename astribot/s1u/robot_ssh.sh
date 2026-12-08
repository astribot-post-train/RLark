#!/usr/bin/env bash
# robot_ssh.sh [name]: run once on a machine people work from (the 5090, a workstation). After that, `ssh s1u-083`
# reaches that robot's x86 and `ssh s1u-083-orin` reaches its Orin through it, with keys only.
# - This machine's key goes on RLark's SSH key page as <name> (default: the host name). The Addon s1u-robot puts
#   the page's keys on every robot it runs on.
# - With the robots' password, asked for once, the key also goes on every robot's x86 and Orin from here, so those
#   s1u-robot does not reach (the vendor's, or one cut off from the site) take it too. The key line is the one
#   s1u-robot places, so it takes the line over when it gets the robot.
# - ~/.ssh/rlark/ holds the ssh_config and known_hosts, and ~/.ssh/config includes them. Run the script again after
#   robots join.
# Needs rlarkctl (or $RLARKCTL) logged in as an operator. An x86's host key must match a key RLark saw for it, or the
# robot is skipped. An Orin's host key is trusted the first time it is seen, reached through its checked x86.
set -euo pipefail
NAME=${1:-$(hostname)}
RLARKCTL=${RLARKCTL:-rlarkctl}
ACCOUNT=astribot ORIN=192.168.0.11 DIR=~/.ssh/rlark
mkdir -p -m 700 "$DIR"
[[ -f ~/.ssh/id_ed25519 ]] || ssh-keygen -q -t ed25519 -N "" -f ~/.ssh/id_ed25519
KEY=$(cut -d' ' -f1,2 ~/.ssh/id_ed25519.pub)
[[ $("$RLARKCTL" sshkey list -o json) == *"\"$KEY\""* ]] ||
  "$RLARKCTL" sshkey add "$NAME" --public-key "$KEY" --notes "robot_ssh.sh on $(hostname)" > /dev/null

# What RLark publishes, and the robots it has no keys from: "node address host-key-fingerprint".
"$RLARKCTL" robot ssh-config > "$DIR/published"
"$RLARKCTL" robot known-hosts > "$DIR/known_hosts"
touch "$DIR/known_hosts.local"
"$RLARKCTL" machine list -o json | python3 -c '
import json, sys
published = {line.split()[1] for line in open(sys.argv[1]) if line.startswith("Host ")}
for m in json.load(sys.stdin):
    if m.get("machine_type") == "Robot" and m.get("phase") == "Joined" and m.get("node_name") not in published:
        print(m["node_name"], m["address"], m["host_key"])
' "$DIR/published" > "$DIR/unpublished"

# Their x86 host keys, kept where they match what RLark saw, and their Host entries.
: > "$DIR/extra"
while read -r node address fingerprint; do
  scanned=$(timeout 6 ssh-keyscan -T 5 -t ed25519 "$address" 2> /dev/null | grep -v '^#' || true)
  if ! ssh-keygen -lf - <<< "$scanned" 2> /dev/null | awk '{print $2}' | grep -qxF "$fingerprint"; then
    echo "$node ($address): skipped, it does not answer or its host key is not the one RLark saw"
    continue
  fi
  ssh-keygen -q -R "$node" -f "$DIR/known_hosts.local" > /dev/null 2>&1 || true
  cut -d' ' -f2,3 <<< "$scanned" | sed "s/^/$node /" >> "$DIR/known_hosts.local"
  printf 'Host %s\n  HostName %s\n  User %s\n  HostKeyAlias %s\n\nHost %s-orin\n  HostName %s\n  User %s\n  ProxyJump %s\n  HostKeyAlias %s-orin\n\n' \
    "$node" "$address" "$ACCOUNT" "$node" "$node" "$ORIN" "$ACCOUNT" "$node" "$node" >> "$DIR/extra"
done < "$DIR/unpublished"

hosts=$(awk '/^Host /{print $2}' "$DIR/published" "$DIR/extra" | xargs)
{
  printf 'Host %s\n  UserKnownHostsFile %s/known_hosts.local %s/known_hosts\n  StrictHostKeyChecking accept-new\n\n' "$hosts" "$DIR" "$DIR"
  cat "$DIR/published" "$DIR/extra"
} > "$DIR/config"
touch ~/.ssh/config
if ! grep -qxF "Include $DIR/config" ~/.ssh/config; then
  { echo "Include $DIR/config"; cat ~/.ssh/config; } > "$DIR/user-config"
  mv "$DIR/user-config" ~/.ssh/config
fi

# The key on every robot's x86 and Orin: the password once.
robots=$(awk '/^Host /{print $2}' "$DIR/published" "$DIR/extra" | grep -v -- '-orin$')
if [[ -n $robots ]]; then
  read -rsp "The robots' password (x86 and Orin), for $(wc -w <<< "$robots") robots: " ROBOT_PASSWORD
  echo
  export ROBOT_PASSWORD SSH_ASKPASS=$DIR/askpass SSH_ASKPASS_REQUIRE=force
  printf '#!/bin/sh\nprintf "%%s\\n" "$ROBOT_PASSWORD"\n' > "$SSH_ASKPASS"
  chmod 700 "$SSH_ASKPASS"
  line="$KEY rlark-operator:$NAME"
  place="umask 077; mkdir -p ~/.ssh; grep -qxF '$line' ~/.ssh/authorized_keys 2> /dev/null || echo '$line' >> ~/.ssh/authorized_keys"
  for node in $robots; do
    (ssh -o ConnectTimeout=8 -o NumberOfPasswordPrompts=1 "$node" "$place" && ssh -o ConnectTimeout=8 -o NumberOfPasswordPrompts=1 "$node-orin" "$place") \
      < /dev/null > /dev/null 2>&1 || echo "$node: the key was not placed on both"&
  done
  wait
  rm "$SSH_ASKPASS"
  unset ROBOT_PASSWORD SSH_ASKPASS SSH_ASKPASS_REQUIRE
fi

# Every x86 and Orin, with the key alone.
for host in $hosts; do
  (ssh -o BatchMode=yes -o ConnectTimeout=8 "$host" true < /dev/null > /dev/null 2>&1 && echo "ok   $host" || echo "FAIL $host") &
done | sort -k2
wait
