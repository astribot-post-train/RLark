"""The vendor's control process of an S1U (its control centre's page behind the home movement): one message to it
(tell_vendor), and what it publishes of the joints and of who steers the robot (Feed)."""
import json
import socket
import threading
import time
from urllib.request import Request, urlopen

# The home pose (the vendor's move_to_home): the arms and the head; the torso's differs with the motors' version, and it
# is only looked at for being at rest.
HOME = [0.159, -0.022, -1.42, 1.66, -0.345, 0.115, 0.125, -0.159, -0.022, 1.42, 1.66, 0.345, 0.115, -0.125, 0.0, 0.0]
HOME_RADIANS, STILL_RADIANS = 0.05, 0.01
HEAD_RADIANS = 0.15  # the head comes to rest further from HOME than the arms
STEERED = "control_source"  # the code of the refusal while somebody drags, steers or teleoperates the robot
TOLERANCE = [HOME_RADIANS] * 14 + [HEAD_RADIANS] * 2


def tell_vendor(address, message, timeout):
    """One message to the vendor's control process; an exception unless it answers that it succeeded."""
    request = Request("http://%s:%d/msg" % address, data=json.dumps(message).encode(),
                      headers={"Content-Type": "application/json"})
    with urlopen(request, timeout=timeout) as response:
        answer = json.loads(response.read())
    if answer["suc"] is not True:
        raise RuntimeError("the vendor refused: %s" % answer.get("reason"))


class Feed:
    """What the vendor's control process publishes at 20 Hz, read on a thread of its own until it is closed: its
    ``source`` (None: not heard) and the ``frames`` of the last second without a gap, none while it does not read the
    joints. A frame is (at, every joint, the arms' and the head's distance from HOME, each joint's in its TOLERANCE:
    under 1 is at home)."""

    def __init__(self, address):
        self.address, self.source, self.frames, self.closed = address, None, [], False
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        while not self.closed:
            try:
                for text in self.messages():
                    if self.closed:
                        return
                    said = {message["msg_id"]: message["data"] for message in json.loads(text)}
                    self.receive(said["joint_position"]["pos"] if "joint_position" in said else [])
                    self.source = said["control_source"]["source"] if "control_source" in said else None
            except (OSError, ValueError):  # not there, silent for 0.5 s, or it ended
                self.source, self.frames = None, []
                time.sleep(0.1)

    def receive(self, parts):
        """One publication of the joints, by the body's ``parts``: seven in an arm, the head's last."""
        arms = [part for part in parts if len(part) == 7]
        reached = sum(arms + parts[-1:], [])
        at, joints = time.monotonic(), sum(parts, [])
        if len(reached) != len(HOME) or None in joints:  # no joints, or a joint not measured
            self.frames = []
            return
        away = max(abs(joint - home) / tolerance for joint, home, tolerance in zip(reached, HOME, TOLERANCE))
        kept = [frame for frame, after in zip(self.frames, self.frames[1:] + [(at,)]) if after[0] > at - 1.0]
        self.frames = kept + [(at, joints, away)]

    def messages(self):
        """The texts of its WebSocket: a server's frames are not masked, and these are whole."""
        with socket.create_connection(self.address, timeout=0.5) as connection:
            connection.sendall(b"GET /ws HTTP/1.1\r\nHost: control\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                               b"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: cmxhcmstczF1LXBvd2VyIQ==\r\n\r\n")
            stream = connection.makefile("rb")
            if b" 101 " not in stream.readline():
                raise OSError("no WebSocket")
            while stream.readline().strip():
                pass
            while True:
                kind, length = stream.read(2)  # a connection that ended has no two bytes: ValueError
                if length > 125:
                    length = int.from_bytes(stream.read(2 if length == 126 else 8), "big")
                text = stream.read(length)
                if kind & 15 == 1:
                    yield text

    def refusal(self):
        """Why the robot does not move by what is heard first, or ""."""
        until = time.monotonic() + 1.0
        while self.source is None and time.monotonic() < until:
            time.sleep(0.02)
        if self.source is None:
            return "control_unknown"
        if self.source not in ("WEB", "PC"):
            return "%s: %s" % (STEERED, self.source)
        return "" if self.frames else "control_not_ready"

    def still(self, seconds):
        """Whether no joint moved during the last ``seconds``; None while the joints are not read."""
        frames = self.frames
        if not frames or time.monotonic() - frames[-1][0] > 0.5:
            return None
        since = frames[-1][0] - seconds
        recent = [joints for at, joints, _ in frames if at >= since]
        return frames[0][0] <= since and all(max(values) - min(values) < STILL_RADIANS for values in zip(*recent))
