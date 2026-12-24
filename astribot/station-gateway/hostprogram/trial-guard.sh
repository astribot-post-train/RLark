#!/bin/sh
# trial-guard.sh PROGRAM runs before each start of the machine's station-gateway: a trial of an earlier boot gives way
# to the program before it. The first trial a restart cuts short is tried again (.interrupted), the second is the
# version's last (.rejected). This boot's trials are the keeper's (trial.go).
p=$1
[ -e $p.trial ] || exit 0
[ "$(cut -d" " -f2 $p.trial)" != "$(cat /proc/sys/kernel/random/boot_id)" ] || exit 0
d=$(cut -d" " -f1 $p.trial)
cp -p $p.previous $p.back && mv $p.back $p || exit 1
interrupted=$(cat $p.interrupted 2>/dev/null)
if [ "$interrupted" = "$d" ]; then echo $d > $p.rejected; else echo $d > $p.interrupted; fi
mv $p.trial $p.trial-of-an-earlier-boot
