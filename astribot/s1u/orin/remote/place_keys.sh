#!/bin/sh
# place_keys.sh MATCH: runs on the Orin as its account (orin_keys.py sends it): the lines of standard input instead of
# the account's keys that match MATCH.
umask 077
mkdir -p ~/.ssh
touch ~/.ssh/authorized_keys
{ grep -v "$1" ~/.ssh/authorized_keys; cat; } > ~/.ssh/authorized_keys.rlark \
  && mv ~/.ssh/authorized_keys.rlark ~/.ssh/authorized_keys
