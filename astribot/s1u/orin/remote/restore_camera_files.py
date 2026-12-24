"""Runs on an S1U Orin as its account when the Addon leaves the robot (orin.py) or RLark gives it back
(release_entry.sh): the vendor's camera files as camera_timestamps.py kept them. The camera driver is left stopped:
start_vendor.sh starts it the vendor's way.

    python3 - CHANGED    the JSON of camera_timestamps.changed_files()
"""
import hashlib
import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

changed = json.loads(sys.argv[1])
home = Path.home()
kept = home / changed["kept"]
subprocess.run(["bash", str(home / changed["stop"])], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
record = kept / "written.json"
written = json.loads(record.read_text()) if record.exists() else {}
for name, original in changed["files"].items():
    path = home / name
    if not path.exists() or not (kept / original).exists():
        continue  # one the vendor's software has no more is not made again
    md5 = hashlib.md5(path.read_bytes()).hexdigest()
    if written.get(original, md5) == md5:  # else the vendor has replaced it since: newer than the kept one, it stays
        staged = path.with_name(path.name + ".rlark")
        shutil.copyfile(kept / original, staged)
        shutil.copymode(path, staged)
        os.replace(staged, path)
for name in changed["added"]:
    (home / name).unlink(missing_ok=True)
