#!/bin/sh
# take_back.sh LAUNCHER OPERATOR: runs on the Orin as its account (orin.py sends it) when the Addon leaves the robot: the
# list of payloads, the adb key, the line commented out of LAUNCHER (end_stopped.sh), people's keys, whose comments start
# with OPERATOR, and the x86's own login, after which nothing reaches the Orin as the account.
rm -f ~/rl/.rlark-payloads ~/.android/adbkey_rlark
sed -i 's/^#s1u-stopped# //' ~/"$1"
sed -i -e '/ s1u-robot$/d' -e "/$2/d" ~/.ssh/authorized_keys
