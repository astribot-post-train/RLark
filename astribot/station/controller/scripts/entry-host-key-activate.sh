# Puts the keys entry-host-key.sh made in place of the factory's.
set -eu
d=/etc/ssh/rlark-next
rm -f /etc/ssh/ssh_host_*_key /etc/ssh/ssh_host_*_key.pub
mv $d/ssh_host_* /etc/ssh/
rmdir $d
systemctl restart ssh 2>/dev/null || systemctl restart sshd
