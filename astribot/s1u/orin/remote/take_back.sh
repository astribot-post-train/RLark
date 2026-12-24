#!/bin/sh
# take_back.sh LAUNCHER [OPERATOR]: runs on the Orin as its account when RLark gives the robot back: the adb key, the
# line commented out of LAUNCHER (end_stopped.sh) and the x86's own login, after which nothing reaches the Orin as the
# account. With OPERATOR the Addon leaves for good: the list of payloads and people's keys, whose comments start with
# it.
rm -f ~/.android/adbkey_rlark
[ -z "${2:-}" ] || rm -f ~/rl/.rlark-payloads
[ ! -e ~/"$1" ] || sed -i 's/^#s1u-stopped# //' ~/"$1"
[ ! -e ~/.ssh/authorized_keys ] || sed -i -e '/ s1u-robot$/d' ${2:+-e "/$2/d"} ~/.ssh/authorized_keys
