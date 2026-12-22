"""What a node's device plugins are and offer, from kubectl's JSON on standard input (upgrade-cluster.sh).

device_plugins.py pods     the pods of a node: NAMESPACE/NAME and whether it is Ready, of each device plugin
device_plugins.py missing  a node: RESOURCE OFFERED/CAPACITY of each device resource it offers fewer of than it has
"""
import json
import sys

PLUGIN_DIRECTORY = "/var/lib/kubelet/device-plugins"


def is_device_plugin(pod):
    """A DaemonSet's pod that registers with the kubelet: it mounts the kubelet's plugin directory."""
    of_daemonset = any(owner["kind"] == "DaemonSet" for owner in pod["metadata"].get("ownerReferences", []))
    host_paths = [volume.get("hostPath", {}).get("path", "") for volume in pod["spec"].get("volumes", [])]
    return of_daemonset and any(path.rstrip("/") == PLUGIN_DIRECTORY for path in host_paths)


def print_plugin_pods(pods):
    for pod in filter(is_device_plugin, pods["items"]):
        conditions = pod["status"].get("conditions", [])
        ready = any(c["type"] == "Ready" and c["status"] == "True" for c in conditions)
        print(f'{pod["metadata"]["namespace"]}/{pod["metadata"]["name"]}', ready)


def print_missing(node):
    offered, capacity = node["status"]["allocatable"], node["status"]["capacity"]
    # A device's resource has a vendor's domain: nvidia.com/gpu.
    devices = [resource for resource in capacity if "/" in resource]
    print(" ".join(f"{d} {offered.get(d)}/{capacity[d]}" for d in devices if offered.get(d) != capacity[d]))


{"pods": print_plugin_pods, "missing": print_missing}[sys.argv[1]](json.load(sys.stdin))
