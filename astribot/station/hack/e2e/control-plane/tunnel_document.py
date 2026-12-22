"""A machine's WireGuard document as station-controller computes it (control-plane.sh, document).

Its peers are read from standard input, a line each: PUBLIC_KEY MACHINE_ADDRESS TUNNEL_ADDRESS.
"""
import argparse
import json
import sys

parser = argparse.ArgumentParser()
parser.add_argument("address", help="the machine's own tunnel address")
parser.add_argument("--name", action="append", default=[], help="NAME=ADDRESS the site network declares")
parser.add_argument("--dns", action="append", default=[], help="a name server of the site")
arguments = parser.parse_args()

document = {
    "interface": "st-wg0",
    "address": f"{arguments.address}/32",
    "listenPort": 51820,
    "mtu": 1380,
    "peers": [],
    "routes": ["10.254.240.0/24"],
}
for line in sys.stdin:
    key, machine, tunnel = line.split()
    document["peers"].append(
        {"publicKey": key, "endpoint": f"{machine}:51820", "allowedIPs": [f"{tunnel}/32"], "keepaliveSeconds": 25})
if arguments.name:
    document["names"] = [dict(zip(("name", "address"), name.split("="))) for name in arguments.name]
if arguments.dns:
    document["dns"] = arguments.dns
print(json.dumps(document))
