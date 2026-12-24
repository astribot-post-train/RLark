#!/bin/sh
# authorize_key.sh: runs on the Orin as its account (orin_keys.py sends it): the key on standard input logs in from now
# on.
umask 077
mkdir -p ~/.ssh
line=$(cat)
grep -qxF "$line" ~/.ssh/authorized_keys 2>/dev/null || echo "$line" >> ~/.ssh/authorized_keys
