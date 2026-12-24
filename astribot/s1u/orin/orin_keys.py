"""The keys of the account on the Orin (orin.py): the x86's own login, people's keys, the site's adb key."""
import hashlib
import os
import subprocess
from pathlib import Path

import orin_ssh

# People's keys (the job secret robot-ssh-keys the gateway keeps from RLark's SSH key page, mounted at SSH_KEYS), which
# log in to the Orin's account too; each line placed ends with a comment that starts with OPERATOR. What the Orin is
# known by, its host keys and its account's own keys, goes on the Node as SSH_KEYS_ANNOTATION.
SSH_KEYS, OPERATOR, SSH_KEYS_ANNOTATION = "/ssh-keys/authorized_keys", " rlark-operator:", "rlark.io/orin-ssh-keys"
LISTED = "grep '%s' ~/.ssh/authorized_keys 2>/dev/null | tr '\\n' ','" % OPERATOR
PLACE_KEYS = ("umask 077; mkdir -p ~/.ssh; touch ~/.ssh/authorized_keys; { grep -v '%s' ~/.ssh/authorized_keys; cat; } "
              "> ~/.ssh/authorized_keys.rlark && mv ~/.ssh/authorized_keys.rlark ~/.ssh/authorized_keys" % OPERATOR)
AUTHORIZE = ('umask 077; mkdir -p ~/.ssh; line=$(cat); grep -qxF "$line" ~/.ssh/authorized_keys 2>/dev/null '
             '|| echo "$line" >> ~/.ssh/authorized_keys')


def log_in(orin, key):
    """The site's ssh key authorized on the Orin, by the password the first time: why it is not, or ""."""
    if orin.login.ssh(key, "true").returncode == 0:
        return ""
    public = subprocess.run(["ssh-keygen", "-y", "-f", orin_ssh.ACCESS + "/ssh_key"], capture_output=True,
                            text=True, check=True).stdout.strip() + " s1u-robot"
    login = orin.login.ssh(key, AUTHORIZE, public.encode(), True)
    if login.returncode:
        return orin_ssh.said(login)
    print("First login to the Orin by password: the site's ssh key is authorized there now", flush=True)
    return ""


def place_adb_key(orin, key):
    """The site's adb key as the account's, where the Addon has one."""
    if not os.path.exists(orin_ssh.ACCESS + "/adb_key"):
        return []
    wanted = Path(orin_ssh.ACCESS + "/adb_key").read_bytes()
    held = orin.login.read(key, dict(adb_key="sha256sum ~/.android/adbkey_rlark 2>/dev/null | cut -c1-64"))
    if held["adb_key"] == hashlib.sha256(wanted).hexdigest():
        return []
    return [orin.login.ssh(key, "umask 077; mkdir -p ~/.android; cat > ~/.android/adbkey_rlark", wanted)]


def place_operator_keys(orin, key, result):
    """People's keys as the account's (the steps taken), and the Orin's own keys in ``result``."""
    wanted = []
    if os.path.exists(SSH_KEYS):
        wanted = sorted(line for line in Path(SSH_KEYS).read_text().splitlines() if line.strip())
    read = orin.login.read(key, dict(
        placed=LISTED,
        host="cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub | tr '\\n' ','",
        clients="cut -d' ' -f1,2 ~/.ssh/id_*.pub 2>/dev/null | tr '\\n' ','"))
    placed, host, clients = (sorted(line for line in read.get(name, "").split(",") if line)
                             for name in ("placed", "host", "clients"))
    result["ssh_keys"] = dict(account=orin.login.user, address=orin.login.address, host=host, clients=clients)
    if placed == wanted:
        return []
    print("People's ssh keys on the Orin: %d" % len(wanted), flush=True)
    return [orin.login.ssh(key, PLACE_KEYS, "".join(line + "\n" for line in wanted).encode())]
