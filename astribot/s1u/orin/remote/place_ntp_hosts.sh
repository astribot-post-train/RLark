#!/bin/sh
# place_ntp_hosts.sh ACCOUNT: runs on the Orin as root (orin_host.py sends it): RLark's lines of /etc/hosts are those of
# the account's ~/rl/.s1u-ntp-hosts, the vendor's as they were.
sed -i '/ # s1u-robot$/d' /etc/hosts && cat "$(getent passwd "$1" | cut -d: -f6)/rl/.s1u-ntp-hosts" >> /etc/hosts
