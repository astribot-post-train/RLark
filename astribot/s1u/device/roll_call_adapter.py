"""The device layer's side of a roll call (roll_call.py): the socket it serves on the node, for root alone."""
import http.client
import json
import socket
import stat
from pathlib import Path

ADAPTER = Path("/host/roll-call.sock")
ADAPTER_ERRORS = (RuntimeError, ValueError, OSError, http.client.HTTPException)


class UnixConnection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("localhost", timeout=0.75)
        self.path = str(path)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


class Adapter:
    """The device layer's roll-call socket: its nod, lamp and voice."""

    def __init__(self, path=ADAPTER):
        self.path = path

    def available(self):
        try:
            info = self.path.lstat()
            return stat.S_ISSOCK(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o077
        except OSError:
            return False

    def __call__(self, action, operation, **fields):
        connection = UnixConnection(self.path)
        try:
            connection.request("POST", "/roll-call/v1", json.dumps(dict(
                action=action, request_id=operation["request_id"], node_uid=operation["node_uid"], **fields)),
                {"Content-Type": "application/json"})
            response = connection.getresponse()
            if response.status != 200:
                raise RuntimeError("roll_call_adapter_refused")
            return json.loads(response.read())
        finally:
            connection.close()
