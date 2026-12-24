"""The roll calls asked for and what became of each (roll_call.py), kept in a database on the host: an operation is a
request_id for a node_uid, its phase and why."""
import sqlite3
import threading

ACTIVE = ("homing", "nodding", "answering", "stopping", "stop_unconfirmed")


class UnderWay:
    """The roll call under way or the last one (``current``, {} before the first), and its interruption (``cancel``,
    for ``reason``): what the home movement (pose.py) knows of it."""

    def __init__(self):
        self.current, self.reason, self.cancel = {}, "", threading.Event()

    def active(self):
        return self.current.get("phase") in ACTIVE

    def interrupt(self, reason):
        # Pose's stop path must never wait for a device command or contend with the roll call's worker.
        if self.active():
            self.reason = reason
            self.cancel.set()


class Operations:
    def __init__(self, path):
        self.db = sqlite3.connect(str(path), check_same_thread=False)
        self.db.row_factory = sqlite3.Row
        with self.db:
            self.db.execute("""CREATE TABLE IF NOT EXISTS operations (
                request_id TEXT NOT NULL, node_uid TEXT NOT NULL, phase TEXT NOT NULL, reason TEXT NOT NULL,
                PRIMARY KEY (request_id, node_uid)
            )""")

    def last(self):
        """The operation under way, else the last one asked for, {} before the first."""
        slots = ", ".join("?" for _ in ACTIVE)
        last = self.db.execute("SELECT * FROM operations ORDER BY (phase IN (" + slots + ")) DESC, rowid DESC LIMIT 1",
                               ACTIVE).fetchone()
        return dict(last or {})

    def find(self, operation):
        """What became of ``operation``, None when it was never asked for."""
        found = self.db.execute("SELECT * FROM operations WHERE request_id=? AND node_uid=?",
                                (operation["request_id"], operation["node_uid"])).fetchone()
        return found and dict(found)

    def save(self, operation):
        with self.db:
            self.db.execute("""INSERT INTO operations (request_id, node_uid, phase, reason)
                VALUES (:request_id, :node_uid, :phase, :reason) ON CONFLICT(request_id, node_uid)
                DO UPDATE SET phase=excluded.phase, reason=excluded.reason""", operation)

    def close_ahead(self, operation):
        """``operation`` closed before it was started: its start, when it comes, starts nothing."""
        with self.db:
            self.db.execute("""INSERT OR IGNORE INTO operations
                VALUES (:request_id, :node_uid, 'closed', 'stop')""", operation)
