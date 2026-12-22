"""Compile a reviewed site inventory into the targets value of both monitoring Addons."""
import hashlib
import json
from pathlib import Path
import sys
from uuid import UUID


def by_name(rows):
    result = {row["metadata"]["name"]: row for row in rows}
    if len(result) != len(rows):
        raise ValueError("ambiguous node")
    return result


def target(cluster, member, node):
    """name:memberUID:managementUID of a robot whose two records are of the same live amd64 Linux node."""
    name = member["metadata"]["name"]
    info = member["status"]["nodeInfo"]
    member_uid, management_uid = (str(UUID(record["metadata"]["uid"])) for record in (member, node))
    runs_exporter = info["architecture"] == "amd64" and info["operatingSystem"] == "linux"
    same_node = node["metadata"]["namespace"] == cluster and node["status"]["kubernetesNodeUID"] == member_uid
    being_deleted = any(record["metadata"].get("deletionTimestamp") for record in (member, node))
    if not runs_exporter or not same_node or being_deleted:
        raise ValueError("unexpected node identity: " + name)
    return ":".join([name, member_uid, management_uid])


def compile_targets(site, members, management):
    names = site["nodes"]
    # The Gateway answers for at most 100 nodes a request.
    if not names or len(names) > 100 or names != sorted(set(names)):
        raise ValueError("expected unique, sorted targets")
    local, remote = by_name(members["items"]), by_name(management)
    value = ";".join(target(site["cluster"], local[name], remote[name]) for name in names)
    digest = hashlib.sha256(value.encode()).hexdigest()
    if digest != site["sha256"]:
        raise ValueError(f"node instances changed (sha256 {digest}), review the site before deployment")
    return value


if __name__ == "__main__":
    print(compile_targets(*(json.loads(Path(path).read_text()) for path in sys.argv[1:])))
