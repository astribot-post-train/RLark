"""Compile a reviewed site inventory into the targets value of both monitoring Addons."""
import hashlib
import json
from pathlib import Path
import sys
from uuid import UUID


def compile_targets(site, members, management):
    names = site["nodes"]
    if not names or len(names) > 100 or names != sorted(set(names)):
        raise ValueError("expected unique, sorted targets")
    def by_name(rows):
        result = {row["metadata"]["name"]: row for row in rows}
        if len(result) != len(rows):
            raise ValueError("ambiguous node")
        return result

    local = by_name(members["items"])
    remote = by_name(management)
    targets = []
    for name in names:
        member, node = local[name], remote[name]
        info = member["status"]["nodeInfo"]
        uid = str(UUID(member["metadata"]["uid"]))
        if (info["architecture"] != "amd64" or info["operatingSystem"] != "linux"
                or node["metadata"]["namespace"] != site["cluster"]
                or node["status"]["kubernetesNodeUID"] != uid
                or any(r["metadata"].get("deletionTimestamp") for r in (member, node))):
            raise ValueError("unexpected node identity: " + name)
        targets.append(":".join([name, uid, str(UUID(node["metadata"]["uid"]))]))
    value = ";".join(targets)
    if hashlib.sha256(value.encode()).hexdigest() != site["sha256"]:
        raise ValueError("node instances changed, review the site before deployment")
    return value


if __name__ == "__main__":
    print(compile_targets(*(json.loads(Path(path).read_text()) for path in sys.argv[1:])))
