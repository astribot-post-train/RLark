#!/bin/sh
# switch_payload.sh NAME VERSION: runs on the Orin as its account (orin_payloads.py sends it): ~/rl/NAME is NAME.VERSION
# from now on, the older versions go.
set -e
cd ~/rl
ln -sfnT "$1.$2" "$1"
ls -d "$1".???????????????? | grep -v "$2\$" | xargs -r rm -rf
