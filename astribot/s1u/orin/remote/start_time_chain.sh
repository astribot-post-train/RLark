#!/bin/sh
# start_time_chain.sh PROGRAM ROBOT_ADDRESS: runs on the Orin as root (orin_host.py sends it) and starts ptp4l or
# phc2sys as the vendor's script starts them, on the interface towards the x86.
device=$(ip route get "$2" | grep -o 'dev [^ ]*' | cut -d' ' -f2)
case $1 in
  ptp4l) set -- ptp4l -i "$device" -s -m -H --tx_timestamp_timeout 100 ;;
  phc2sys) set -- phc2sys -s "$device" -c CLOCK_REALTIME -w -m -S 1.0 ;;
esac
setsid nohup "$@" > "/tmp/s1u-$1.log" 2>&1 < /dev/null &
