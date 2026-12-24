#!/bin/sh
# end_stopped.sh PATTERN LAUNCHER: runs on the Orin as its account (orin.py sends it): comments the vendor process whose
# command line matches PATTERN out of LAUNCHER, a file of the account's home, and ends it. Prints what it ended.
sed -i -E "\\#$1# s/^[^#]/#s1u-stopped# &/" ~/"$2"
pkill -e -f -- "$1" || true
