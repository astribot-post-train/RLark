#!/bin/sh
# switch_payload.sh NAME VERSION: runs on the Orin as its account (orin_payloads.py sends it): ~/rl/NAME is NAME.VERSION
# from now on, the older versions go.
set -e
cd ~/rl
# A directory there before the versions is kept aside.
[ -L "$1" ] || [ ! -e "$1" ] || mv "$1" "$1.before_$2"
ln -sfn "$1.$2" "$1"
ls -d "$1".* | grep -v -e "$2\$" -e before_ | xargs -r rm -rf
