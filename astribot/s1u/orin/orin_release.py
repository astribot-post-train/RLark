"""The script RLark runs on an Orin whose robot goes back to its vendor (the Addon's
bootstrap/handover/release-entry.sh, printed by ``orin.py --release-entry``): this container is gone by then, so
release_entry.sh is sent with the same programs orin.py's own removal runs."""
import shlex
from pathlib import Path

import camera_timestamps

HERE = Path(__file__).resolve().parent
AS_ACCOUNT = 'sudo -Hu "$SUDO_USER" '
PROGRAMS = {"remote/restore_camera_files.py": AS_ACCOUNT + "python3 -",
            "remote/start_vendor.sh": AS_ACCOUNT + "sh -es", "remote/take_back_system.sh": "sh -es",
            "remote/take_back.sh": AS_ACCOUNT + "sh -es"}
HEAD = """#!/bin/sh
# Generated from astribot/s1u/orin/release_entry.sh and the programs it runs (orin.py --release-entry).
set -eu
: "${SUDO_USER:?run through sudo}"
"""
FUNCTION = """
%s() {
  %s "$@" <<'END_OF_PROGRAM'
%sEND_OF_PROGRAM
}
"""


def release_entry():
    """Each of PROGRAMS as a shell function of its name, the camera files to restore, then release_entry.sh."""
    functions = [FUNCTION % (Path(program).stem, runner, (HERE / program).read_text())
                 for program, runner in PROGRAMS.items()]
    return "".join([HEAD, *functions, "\nchanged_camera_files=%s\n\n" % shlex.quote(camera_timestamps.changed_files()),
                    (HERE / "release_entry.sh").read_text()])
