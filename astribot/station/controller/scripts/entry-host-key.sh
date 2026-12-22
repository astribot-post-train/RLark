# Makes the entry device host keys of its own, once, and names the ED25519 one.
set -eu
d=/etc/ssh/rlark-next
if [ ! -e $d/ssh_host_ed25519_key ]; then
  rm -rf $d; mkdir -m 700 $d
  for t in ed25519 ecdsa rsa; do ssh-keygen -q -t $t -N '' -f $d/ssh_host_${t}_key; done
fi
ssh-keygen -lf $d/ssh_host_ed25519_key.pub | cut -d' ' -f2
