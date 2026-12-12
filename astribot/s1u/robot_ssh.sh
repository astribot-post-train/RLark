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
# robot_ssh.sh --refresh: only the ssh_config and known_hosts again, as RLark publishes them now, keeping what the
# last full run found of robots that publish nothing yet. A timer runs it on a shared machine with a service
# account of role user (rlarkctl's RLARKCTL_TOKEN or --token-file), not someone's operator login.
# A full run needs rlarkctl (or $RLARKCTL) logged in as an operator: it adds the key to the SSH key page and reads
# the machines. RLark has no keys from such a robot yet and knows it by its Orin's address on the site's network:
# the Orin's host key must be the one RLark saw there, or the robot is skipped, and the x86 behind it is trusted the
# first time it is seen.
set -euo pipefail
NAME=${1:-$(hostname)}
RLARKCTL=${RLARKCTL:-rlarkctl}
ACCOUNT=astribot X86=192.168.0.10 DIR=~/.ssh/rlark
mkdir -p -m 700 "$DIR"
# What RLark publishes, read whole before anything is written: a refresh that cannot reach RLark changes nothing.
published=$("$RLARKCTL" robot ssh-config)
known_hosts=$("$RLARKCTL" robot known-hosts)
printf '%s\n' "$published" > "$DIR/published"
printf '%s\n' "$known_hosts" > "$DIR/known_hosts"
write_config() {
  # An extra entry of a robot RLark publishes now goes: ssh merges both entries of a name, so the extra one's ProxyJump
  # through the Orin, whose published entry jumps through the x86, would loop, each hop one more ssh process.
  awk 'NR == FNR { if (/^Host /) published[$2]; next } /^Host / { keep = !($2 in published) } keep' \
    "$DIR/published" "$DIR/extra" > "$DIR/extra.new"
  mv "$DIR/extra.new" "$DIR/extra"
  hosts=$(awk '/^Host /{print $2}' "$DIR/published" "$DIR/extra" | xargs)
  {
    printf 'Host %s\n  UserKnownHostsFile %s/known_hosts.local %s/known_hosts\n  StrictHostKeyChecking accept-new\n\n' "$hosts" "$DIR" "$DIR"
    cat "$DIR/published" "$DIR/extra"
  } > "$DIR/config"
}
if [[ $NAME == --refresh ]]; then
  touch "$DIR/extra" "$DIR/known_hosts.local"
  write_config
  exit
fi
[[ -f ~/.ssh/id_ed25519 ]] || ssh-keygen -q -t ed25519 -N "" -f ~/.ssh/id_ed25519
KEY=$(cut -d' ' -f1,2 ~/.ssh/id_ed25519.pub)
[[ $("$RLARKCTL" sshkey list -o json) == *"\"$KEY\""* ]] ||
  "$RLARKCTL" sshkey add "$NAME" --public-key "$KEY" --notes "robot_ssh.sh on $(hostname)" > /dev/null

# The robots RLark has no keys from: "node address host-key-fingerprint".
: > "$DIR/known_hosts.local"
"$RLARKCTL" machine list -o json | python3 -c '
import json, sys
published = {line.split()[1] for line in open(sys.argv[1]) if line.startswith("Host ")}
for m in json.load(sys.stdin):
    if m.get("machine_type") == "Robot" and m.get("phase") == "Joined" and m.get("node_name") not in published:
        print(m["node_name"], m["address"], m["host_key"])
' "$DIR/published" > "$DIR/unpublished"

# Their Orins' host keys, kept where they match what RLark saw, and their Host entries.
: > "$DIR/extra"
while read -r node address fingerprint; do
  scanned=$(timeout 6 ssh-keyscan -T 5 -t ed25519 "$address" 2> /dev/null | grep -v '^#' || true)
  if ! ssh-keygen -lf - <<< "$scanned" 2> /dev/null | awk '{print $2}' | grep -qxF "$fingerprint"; then
    echo "$node ($address): skipped, it does not answer or its host key is not the one RLark saw"
    continue
  fi
  cut -d' ' -f2,3 <<< "$scanned" | sed "s/^/$node-orin /" >> "$DIR/known_hosts.local"
  printf 'Host %s-orin\n  HostName %s\n  User %s\n  HostKeyAlias %s-orin\n\nHost %s\n  HostName %s\n  User %s\n  ProxyJump %s-orin\n  HostKeyAlias %s\n\n' \
    "$node" "$address" "$ACCOUNT" "$node" "$node" "$X86" "$ACCOUNT" "$node" "$node" >> "$DIR/extra"
done < "$DIR/unpublished"

write_config
touch ~/.ssh/config
if ! grep -qxF "Include $DIR/config" ~/.ssh/config; then
  { echo "Include $DIR/config"; cat ~/.ssh/config; } > "$DIR/user-config"
  mv "$DIR/user-config" ~/.ssh/config
fi

# The key on every robot's x86 and Orin: their passwords asked for once.
robots=$(awk '/^Host /{print $2}' "$DIR/published" "$DIR/extra" | grep -v -- '-orin$')
if [[ -n $robots ]]; then
  echo "The key goes on the x86 and Orin of $(wc -w <<< "$robots") robots."
  read -rsp "The x86 password: " X86_PASSWORD && echo
  read -rsp "The Orin password: " ORIN_PASSWORD && echo
  export SSH_ASKPASS=$DIR/askpass SSH_ASKPASS_REQUIRE=force
  printf '#!/bin/sh\nprintf "%%s\\n" "$ROBOT_PASSWORD"\n' > "$SSH_ASKPASS"
  chmod 700 "$SSH_ASKPASS"
  line="$KEY rlark-operator:$NAME"
  place="umask 077; mkdir -p ~/.ssh; grep -qxF '$line' ~/.ssh/authorized_keys 2> /dev/null || echo '$line' >> ~/.ssh/authorized_keys"
  # The Orins first: the way to some x86 is through its Orin, by the key placed there.
  for suffix in -orin ""; do
    password=$X86_PASSWORD
    [[ -z $suffix ]] || password=$ORIN_PASSWORD
    for node in $robots; do
      ROBOT_PASSWORD=$password ssh -o ConnectTimeout=8 -o NumberOfPasswordPrompts=1 "$node$suffix" "$place" < /dev/null > /dev/null 2>&1 ||
        echo "$node$suffix: the key was not placed (a wrong password, or it is not reached)" &
    done
    wait
  done
  rm "$SSH_ASKPASS"
  unset X86_PASSWORD ORIN_PASSWORD SSH_ASKPASS SSH_ASKPASS_REQUIRE
fi

# Every x86 and Orin, with the key alone.
for host in $hosts; do
  (ssh -o BatchMode=yes -o ConnectTimeout=8 "$host" true < /dev/null > /dev/null 2>&1 && echo "ok   $host" || echo "FAIL $host") &
done | sort -k2
wait
