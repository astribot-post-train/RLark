#!/bin/bash
# Bring a dev machine back as its node after its task started, from what KPFS keeps, whatever CUDA 13 image (Ubuntu 22.04,
# with torch) it started on:
#
#     bash /kpfs-regular/post_train/rlark/container-nodes/start.sh ksyun-dev-1
#
# KPFS holds this file, the Debian packages (debs/) and each node's state directory with its programs and keys.
set -euo pipefail
nodes=$(cd "$(dirname "$0")" && pwd)
state=$nodes/$1
log=/root/xl_logs/container-node.log

# A second one would end every pod of the first. A program replaced while it runs shows its new name, or "(deleted)";
# readlink fails for the processes without a file, which says nothing.
running=$(readlink /proc/[0-9]*/exe | grep '/container-node[^/]*$' || true)
if [ -n "$running" ]; then
    echo "container-node is running already: $running, log $log"
    exit
fi
dpkg -i "$nodes"/debs/*.deb
mkdir -p /mnt/xc_kpfs "$(dirname $log)"
# Each site mounts its own KPFS (/kpfs-regular, /qy-kpfs-regular): link the one this file is on.
ln -sfn "/$(cut -d/ -f2 <<< "$nodes")" /mnt/xc_kpfs/regular
# The GPU keepalive's Python (config.yaml), on the image's torch.
/usr/local/bin/python3 -m venv --without-pip --system-site-packages /opt/fleet
# An image saved on another node brings that node's tunnel with it.
rm -rf /run/station-network
setsid nohup "$state/bin/container-node" --config "$state/config.yaml" > $log 2>&1 < /dev/null &
echo "container-node started: $log"
