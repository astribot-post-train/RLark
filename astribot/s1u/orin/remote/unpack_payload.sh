#!/bin/sh
# unpack_payload.sh NAME.VERSION: runs on the Orin as its account (orin_payloads.py sends it): the tar.gz on standard
# input as ~/rl/NAME.VERSION, in place of what an unpacking cut short left there.
set -e
rm -rf ~/rl/"$1"
mkdir -p ~/rl/"$1"
tar -xz -C ~/rl/"$1"
