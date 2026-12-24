"""The robot x86's host as the node tuner reaches it: its /run/rlark/s1u, and node_profile.sh in its namespaces."""
import json
import os
import subprocess

HOST = "/host"  # the host's /run/rlark/s1u
ON_HOST = "/run/rlark/s1u"


def read_json(path):
    """What the JSON file ``path`` holds, {} where there is none."""
    return json.load(open(path)) if os.path.exists(path) else {}


def host(*arguments, quiet=False):
    """node_profile.sh ``arguments`` in the host's namespaces: (exit code, output), the output in this Pod's log
    too unless ``quiet``."""
    result = subprocess.run(
        ["nsenter", "--target", "1", "--mount", "--uts", "--ipc", "--net", "--",
         "bash", f"{ON_HOST}/node_profile.sh", *arguments],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if not quiet:
        print(result.stdout, end="", flush=True)
    return result.returncode, result.stdout
