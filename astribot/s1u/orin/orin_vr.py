"""VR headset adb probe on the Orin (orin.py): every VR_SECONDS publishes rlark.io/vr-state and rlark.io/vr."""
import base64
import hashlib
import json
import os
import subprocess
import time

import kube

VR_SECONDS, VR_STATE, VR = 10, "rlark.io/vr-state", "rlark.io/vr"


def ssh_fields(blob):
    """The fields of an ssh public key's ``blob``, each after its length."""
    fields, at = [], 0
    while at < len(blob):
        size = int.from_bytes(blob[at:at + 4], "big")
        fields.append(blob[at + 4:at + 4 + size])
        at += 4 + size
    return fields


def adb_public_key(private_key):
    """The adb public key (android_pubkey_encode, base64) of the RSA private key file ``private_key``,
    and its MD5 colon-separated fingerprint as shown in a headset's USB debugging prompt."""
    said = subprocess.run(["ssh-keygen", "-y", "-f", private_key], capture_output=True, text=True, check=True).stdout
    _, exponent, modulus = (int.from_bytes(field, "big") for field in ssh_fields(base64.b64decode(said.split()[1])))
    words = (modulus.bit_length() + 31) // 32
    # struct RSAPublicKey: the modulus's length in words, -1 / modulus mod 2^32, the modulus, its Montgomery RR, the
    # exponent.
    fields = ((words, 4), (-pow(modulus, -1, 1 << 32) % (1 << 32), 4), (modulus, words * 4),
              (pow(2, words * 64, modulus), words * 4), (exponent, 4))
    public = base64.b64encode(b"".join(number.to_bytes(size, "little") for number, size in fields)).decode()
    return public, adb_fingerprint(public)


def adb_fingerprint(public_key):
    """The fingerprint a headset's USB debugging prompt shows for the adb public key ``public_key`` (its first
    field)."""
    digest = hashlib.md5(base64.b64decode(public_key.split()[0])).hexdigest().upper()
    return ":".join(digest[at:at + 2] for at in range(0, len(digest), 2))


def headsets_state(headsets, adb):
    """The one word for all the headsets: ready when one can be used, else what keeps them from it."""
    if not headsets:
        return "none"
    if any(headset["usb"] == "device" and headset["browser"] for headset in headsets):
        return "ready"
    if any(headset["usb"] == "unauthorized" for headset in headsets):
        return "unauthorized"
    if any(headset["usb"] == "device" for headset in headsets):
        return "no_browser"
    return "offline" if adb else "no_adb"


def vr_view(probe, site_key):
    """What the Node shows of the probe's answer: {state, headsets, keys}. keys: the adb server's prompt key first;
    the site's key (``site_key``, (public, fingerprint) or None) stands for its path."""
    keys = []
    if probe["primary"]:
        keys.append(dict(role="prompt", public=probe["primary"].split()[0],
                         fingerprint=adb_fingerprint(probe["primary"])))
    for path in probe["extra"]:
        if path.endswith("adbkey_rlark") and site_key:
            keys.append(dict(role="site", public=site_key[0], fingerprint=site_key[1]))
    return dict(state=headsets_state(probe["headsets"], probe["adb"]), headsets=probe["headsets"], keys=keys)


def watch_vr(orin, access_dir):
    """Every VR_SECONDS, the VR headsets on the Orin (remote/vr_probe.py) on the Node as they change."""
    site_key = adb_public_key(access_dir + "/adb_key") if os.path.exists(access_dir + "/adb_key") else None
    shown = {}
    while True:
        try:
            shown = show_headsets(orin, site_key, shown)
        except Exception as error:  # the Orin or the cluster away: looked at again
            print("VR on the Orin: %s: %s" % (type(error).__name__, error), flush=True)
        time.sleep(VR_SECONDS)


def show_headsets(orin, site_key, shown):
    """One look: what the Node shows after it, ``shown`` where nothing changed or the Orin did not answer."""
    known, _ = orin.trust.known()
    answer = known and orin.login.run(known, "remote/vr_probe.py")
    if not answer or answer.returncode:
        return shown
    view = vr_view(json.loads(answer.stdout), site_key)
    if view == shown:
        return shown
    kube.patch_node(dict(labels={VR_STATE: view["state"]}, annotations={VR: json.dumps(view)}))
    if shown.get("state") != view["state"]:
        headsets = ["%s %s %s" % (item["name"], item["serial"], item["usb"]) for item in view["headsets"]]
        print("VR: %s %s" % (view["state"], ", ".join(headsets)), flush=True)
    return view
