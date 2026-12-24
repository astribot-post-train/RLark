#!/usr/bin/env bash
# robot_ssh.sh [name]: run once on a machine people work from (the 5090, a workstation). After that, `ssh <robot>`
# reaches that robot's x86 and `ssh <robot>-orin` reaches its Orin through it, with keys only.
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

read_published() {
  # What RLark publishes, read whole before anything is written: a refresh that cannot reach RLark changes nothing.
  local published known_hosts
  published=$("$RLARKCTL" robot ssh-config)
  known_hosts=$("$RLARKCTL" robot known-hosts)
  printf '%s\n' "$published" > "$DIR/published"
  printf '%s\n' "$known_hosts" > "$DIR/known_hosts"
}

host_names() {  # every x86 and Orin with a Host entry
  awk '/^Host /{print $2}' "$DIR/published" "$DIR/extra"
}

write_config() {
  # An extra entry of a robot RLark publishes now goes: ssh merges both entries of a name, so the extra one's ProxyJump
  # through the Orin, whose published entry jumps through the x86, would loop, each hop one more ssh process.
  awk 'NR == FNR { if (/^Host /) published[$2]; next } /^Host / { keep = !($2 in published) } keep' \
    "$DIR/published" "$DIR/extra" > "$DIR/extra.new"
  mv "$DIR/extra.new" "$DIR/extra"
  {
    cat <<CONFIG
Host $(host_names | xargs)
  UserKnownHostsFile $DIR/known_hosts.local $DIR/known_hosts
  StrictHostKeyChecking accept-new

CONFIG
    cat "$DIR/published" "$DIR/extra"
  } > "$DIR/config"
}

add_key_to_rlark() {
  [[ $("$RLARKCTL" sshkey list -o json) == *"\"$KEY\""* ]] ||
    "$RLARKCTL" sshkey add "$NAME" --public-key "$KEY" --notes "robot_ssh.sh on $(hostname)" > /dev/null
}

list_unpublished() {  # the robots RLark has no keys from: "node address host-key-fingerprint"
  "$RLARKCTL" machine list -o json | python3 -c '
import json, sys
published = {line.split()[1] for line in open(sys.argv[1]) if line.startswith("Host ")}
for m in json.load(sys.stdin):
    if m.get("machine_type") == "Robot" and m.get("phase") == "Joined" and m.get("node_name") not in published:
        print(m["node_name"], m["address"], m["host_key"])
' "$DIR/published"
}

write_extra() {
  # The unpublished robots' Host entries, and their Orins' host keys, kept where they match what RLark saw.
  local node address fingerprint scanned
  : > "$DIR/known_hosts.local"
  : > "$DIR/extra"
  while read -r node address fingerprint; do
    scanned=$(timeout 6 ssh-keyscan -T 5 -t ed25519 "$address" 2> /dev/null | grep -v '^#' || true)
    if ! ssh-keygen -lf - <<< "$scanned" 2> /dev/null | awk '{print $2}' | grep -qxF "$fingerprint"; then
      echo "$node ($address): skipped, it does not answer or its host key is not the one RLark saw"
      continue
    fi
    cut -d' ' -f2,3 <<< "$scanned" | sed "s/^/$node-orin /" >> "$DIR/known_hosts.local"
    cat >> "$DIR/extra" <<ENTRIES
Host $node-orin
  HostName $address
  User $ACCOUNT
  HostKeyAlias $node-orin

Host $node
  HostName $X86
  User $ACCOUNT
  ProxyJump $node-orin
  HostKeyAlias $node

ENTRIES
  done < "$DIR/unpublished"
}

include_config() {
  touch ~/.ssh/config
  if ! grep -qxF "Include $DIR/config" ~/.ssh/config; then
    { echo "Include $DIR/config"; cat ~/.ssh/config; } > "$DIR/user-config"
    mv "$DIR/user-config" ~/.ssh/config
  fi
}

place_on() {  # place_on HOST PASSWORD: the key in the account's authorized_keys there
  local place='umask 077
    mkdir -p ~/.ssh
    line=$(cat)
    grep -qxF "$line" ~/.ssh/authorized_keys 2> /dev/null || echo "$line" >> ~/.ssh/authorized_keys'
  ROBOT_PASSWORD=$2 ssh -o ConnectTimeout=8 -o NumberOfPasswordPrompts=1 "$1" "$place" \
    <<< "$KEY rlark-operator:$NAME" > /dev/null 2>&1 ||
    echo "$1: the key was not placed (a wrong password, or it is not reached)"
}

place_key() {
  # The key on every robot's x86 and Orin: their passwords asked for once.
  local robots suffix password node
  robots=$(host_names | awk '!/-orin$/')
  [[ -n $robots ]] || return 0
  echo "The key goes on the x86 and Orin of $(wc -w <<< "$robots") robots."
  read -rsp "The x86 password: " X86_PASSWORD && echo
  read -rsp "The Orin password: " ORIN_PASSWORD && echo
  export SSH_ASKPASS=$DIR/askpass SSH_ASKPASS_REQUIRE=force
  printf '#!/bin/sh\nprintf "%%s\\n" "$ROBOT_PASSWORD"\n' > "$SSH_ASKPASS"
  chmod 700 "$SSH_ASKPASS"
  # The Orins first: the way to some x86 is through its Orin, by the key placed there.
  for suffix in -orin ""; do
    password=$X86_PASSWORD
    [[ -z $suffix ]] || password=$ORIN_PASSWORD
    for node in $robots; do
      place_on "$node$suffix" "$password" &
    done
    wait
  done
  rm "$SSH_ASKPASS"
  unset X86_PASSWORD ORIN_PASSWORD SSH_ASKPASS SSH_ASKPASS_REQUIRE
}

check_logins() {  # every x86 and Orin, with the key alone
  local host
  for host in $(host_names); do
    if ssh -o BatchMode=yes -o ConnectTimeout=8 "$host" true < /dev/null > /dev/null 2>&1; then
      echo "ok   $host"
    else
      echo "FAIL $host"
    fi &
  done | sort -k2
}

mkdir -p -m 700 "$DIR"
read_published
if [[ $NAME == --refresh ]]; then
  touch "$DIR/extra" "$DIR/known_hosts.local"
  write_config
  exit
fi
[[ -f ~/.ssh/id_ed25519 ]] || ssh-keygen -q -t ed25519 -N "" -f ~/.ssh/id_ed25519
KEY=$(cut -d' ' -f1,2 ~/.ssh/id_ed25519.pub)
add_key_to_rlark
list_unpublished > "$DIR/unpublished"
write_extra
write_config
include_config
place_key
check_logins
