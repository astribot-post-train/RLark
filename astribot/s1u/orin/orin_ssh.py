"""The x86's login to its Orin over the robot's internal network (orin.py). The secret at ACCESS holds the site's
ssh_key, the account's password and the adb_key; the password reaches only ssh's askpass and sudo's standard input.
Every command names the host key it trusts the Orin by."""
import os
import shlex
import subprocess
import tempfile
import threading
from pathlib import Path

HERE = Path(__file__).resolve().parent
ACCESS = "/orin-access"


def said(step):
    """The end of what a failed command on the Orin printed, for the state's error."""
    return step.stderr.decode(errors="replace")[-300:]


def fingerprint_of(line):
    """The fingerprint of a known_hosts line's key."""
    listing = subprocess.run(["ssh-keygen", "-lf", "-"], input=line, capture_output=True, text=True).stdout
    return listing.split()[1]


def script(name, *arguments):
    """The command that runs remote/NAME, a shell script, for Login.sudo or where the script reads its standard
    input."""
    return shlex.join(["sh", "-c", (HERE / "remote" / name).read_text(), name, *arguments])


class Login:
    def __init__(self, address, user):
        self.address, self.user = address, user
        self.directory = tempfile.mkdtemp(dir="/dev/shm")
        self.askpass = self.directory + "/askpass"
        Path(self.askpass).write_text("#!/bin/sh\nexec cat %s/password\n" % ACCESS)
        os.chmod(self.askpass, 0o700)

    def scan(self):
        """(host key, fingerprint) the address presents now, or None."""
        line = subprocess.run(["ssh-keyscan", "-T", "5", "-t", "ed25519", self.address],
                              capture_output=True, text=True).stdout.strip()
        return (line.split(None, 1)[1], fingerprint_of(line)) if line else None

    def ssh(self, key, remote, data=b"", password=False):
        """``remote`` on the Orin, which must present ``key``; ``data`` to its standard input."""
        known = self.directory + "/known_hosts"
        # Replaced whole: the camera thread's ssh reads it while a pass writes it.
        staged = "%s.%d" % (known, threading.get_ident())
        Path(staged).write_text("%s %s\n" % (self.address, key))
        os.replace(staged, known)
        command = ["ssh", "-o", "UserKnownHostsFile=" + known, "-o", "StrictHostKeyChecking=yes",
                   "-o", "ConnectTimeout=5", "-o", "LogLevel=ERROR"]
        environment = dict(os.environ)
        if password:
            # Without a terminal ssh asks SSH_ASKPASS, which prints the mounted password to ssh's pipe.
            command += ["-o", "PreferredAuthentications=password", "-o", "PubkeyAuthentication=no",
                        "-o", "NumberOfPasswordPrompts=1"]
            environment.update(DISPLAY="none", SSH_ASKPASS=self.askpass)
        else:
            command += ["-i", ACCESS + "/ssh_key", "-o", "BatchMode=yes"]
        return subprocess.run(command + ["%s@%s" % (self.user, self.address), remote], input=data,
                              capture_output=True, timeout=180, env=environment, start_new_session=password)

    def sudo(self, key, remote):
        """``remote`` as root on the Orin, the password on sudo's standard input and nothing else there (-k: sudo
        asks for it every time, so it never reaches the command)."""
        password = Path(ACCESS + "/password").read_bytes().rstrip(b"\n") + b"\n"
        return self.ssh(key, "sudo -k -S -p '' " + remote, password)

    def upload(self, key, path, data):
        """``data`` as the account's file ``path`` on the Orin (what root then takes from there)."""
        return self.ssh(key, "umask 022; mkdir -p ~/rl && cat > %s" % path, data)

    def run(self, key, program, *arguments):
        """``program``, a file beside this one, as the account on the Orin, sent on standard input."""
        interpreter = "python3 -" if program.endswith(".py") else "sh -s"
        return self.ssh(key, " ".join([interpreter, *map(shlex.quote, arguments)]), (HERE / program).read_bytes())

    def read(self, key, questions):
        """Each answer on the Orin under its name: one that prints nothing does not move the others up a line."""
        script = "; ".join("echo %s=$(%s)" % item for item in questions.items())
        # The vendor's files are Chinese, and a line cut to its length may end inside a character.
        lines = self.ssh(key, script).stdout.decode(errors="replace").splitlines()
        return dict(line.split("=", 1) for line in lines if "=" in line)
