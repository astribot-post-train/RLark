#!/bin/sh
# take_back_system.sh RULE: runs on the Orin as root (orin.py sends it) when the Addon leaves the robot: the cameras' udev
# rule file RULE and RLark's lines of /etc/hosts.
rm -f "$1" && udevadm control --reload-rules && sed -i '/ # s1u-robot$/d' /etc/hosts
