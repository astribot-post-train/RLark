#!/usr/bin/env python3
"""Render a protected MediaMTX config from site settings and credentials."""

import argparse
import ipaddress
import json
import os
import stat
from pathlib import Path


def read_env_file(path):
    lines = (line.strip() for line in path.read_text(encoding="utf-8").splitlines())
    return dict(line.split("=", 1) for line in lines if line and not line.startswith("#"))


def read_protected_json(path):
    if stat.S_IMODE(path.stat().st_mode) & 0o077:
        raise ValueError(f"protected file permissions must be 0600 or stricter: {path}")
    return json.loads(path.read_text(encoding="utf-8"))


def required(values, key):
    value = values.get(key, "")
    if not value:
        raise ValueError(f"missing required setting {key}")
    return value


def render(settings, credentials):
    """The configuration as JSON, which MediaMTX reads as the YAML it is."""
    cidr = ipaddress.ip_network(required(settings, "MEDIAMTX_STATION_SOURCE_CIDR"), strict=False)
    agent = required(settings, "MEDIAMTX_PILOT_AGENT")
    node = required(settings, "MEDIAMTX_PILOT_NODE")
    paths = [f"{agent}/{node}/{view}" for view in ("head", "torso", "wrist_left", "wrist_right")]

    def user(role, permissions, ips=()):
        return {
            "user": required(credentials, f"{role}User"),
            "pass": required(credentials, f"{role}Password"),
            "ips": list(ips),
            "permissions": permissions,
        }

    users = [
        user("publish", [{"action": "publish", "path": path} for path in paths], ips=[str(cidr)]),
        user("reader", [{"action": "read", "path": path} for path in paths]),
        user("control", [{"action": "api"}]),
    ]
    if len({entry["user"] for entry in users}) != len(users):
        raise ValueError("MediaMTX roles must use distinct usernames")

    config = {
        "logLevel": "info",
        "rtsp": True,
        "rtspAddress": ":8554",
        "rtspTransports": ["tcp"],
        "hls": False,
        "rtmp": False,
        "playback": False,
        "srt": False,
        "moq": False,
        "api": True,
        "apiAddress": ":9997",
        "metrics": False,
        "pprof": False,
        "authMethod": "internal",
        "authInternalUsers": users,
        "webrtc": True,
        "webrtcAddress": ":8889",
        "webrtcEncryption": False,
        "webrtcAllowOrigins": [],
        "webrtcLocalUDPAddress": ":8189",
        "webrtcLocalTCPAddress": ":8189",
        "webrtcIPsFromInterfaces": False,
        "webrtcAdditionalHosts": [required(settings, "MEDIAMTX_ICE_ADDITIONAL_HOST")],
        "paths": {"all_others": {"source": "publisher"}},
    }
    return json.dumps(config, indent=2) + "\n"


def write_private_file(path, content):
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(f".{path.name}.tmp")
    with open(os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w", encoding="utf-8") as stream:
        os.fchmod(stream.fileno(), 0o600)
        stream.write(content)
    os.replace(temporary, path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--environment-file", required=True, type=Path)
    parser.add_argument("--credentials-file", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    content = render(read_env_file(args.environment_file), read_protected_json(args.credentials_file))
    write_private_file(args.output, content)
    print(f"Rendered protected MediaMTX configuration at {args.output}")


if __name__ == "__main__":
    main()
