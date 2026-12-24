#!/bin/sh
# trial-guard.sh PROGRAM runs before each start of the machine's station-gateway: a trial of an earlier boot gives way
# to the program before it. The first trial a restart cuts short is tried again (.interrupted), the second is the
# version's last (.rejected). This boot's trials are the keeper's (trial.go).
program=$1
[ -e "$program.trial" ] || exit 0
read -r digest boot < "$program.trial"
[ "$boot" != "$(cat /proc/sys/kernel/random/boot_id)" ] || exit 0
cp -p "$program.previous" "$program.back" && mv "$program.back" "$program" || exit 1
if [ "$(cat "$program.interrupted" 2>/dev/null)" = "$digest" ]; then
  echo "$digest" > "$program.rejected"
else
  echo "$digest" > "$program.interrupted"
fi
mv "$program.trial" "$program.trial-of-an-earlier-boot"
