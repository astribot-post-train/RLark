"""VR headset adb probe on the Orin (orin.py): every VR_SECONDS publishes rlark.io/vr-state and rlark.io/vr."""
import base64
import hashlib
import json
import os
import subprocess
import time

VR_SECONDS, VR_STATE, VR = 10, "rlark.io/vr-state", "rlark.io/vr"

# Run on the Orin as its account (Python 3.8): JSON {adb: whether a server answered, primary: the public key it asks
# headsets to trust, extra: its ADB_VENDOR_KEYS paths, headsets: [{serial, name, usb, browser, devtools}]}. Only the
# running server's socket is asked (adb's own client would start a server without the site's key).
VR_PROBE = r"""import glob, json, os, socket
def ask(*requests):
    connection = socket.create_connection(("127.0.0.1", 5037), 3)
    for request in requests:
        connection.sendall(b"%04x" % len(request) + request.encode())
        if connection.recv(4) != b"OKAY":
            return None
    answer = b""
    while True:
        chunk = connection.recv(65536)
        if not chunk:
            return answer.decode(errors="replace")
        answer += chunk
read = lambda path: open(path).read().strip() if os.path.exists(path) else ""
usb = {read(d + "/serial"): read(d + "/product") for d in glob.glob("/sys/bus/usb/devices/*")
       if read(d + "/idVendor") == "2833" and read(d + "/bDeviceClass") != "09" and read(d + "/serial")}
try:
    listed = ask("host:devices")
except OSError:
    listed = None
states = dict(line.split()[:2] for line in (listed or "")[4:].splitlines() if line.strip())
headsets = []
for serial in sorted(set(usb) | set(states)):
    state = states.get(serial, "no_adb" if listed is None else "absent")
    headset = dict(serial=serial, name=usb.get(serial, ""), usb=state, browser=None, devtools=None)
    if state == "device":
        shell = (ask("host:transport:" + serial, "shell:pm path com.oculus.browser >/dev/null && echo browser; "
                     "grep -q chrome_devtools_remote /proc/net/unix && echo devtools; getprop ro.product.model") or "").split()
        headset.update(browser="browser" in shell, devtools="devtools" in shell,
                       name=headset["name"] or " ".join(word for word in shell if word not in ("browser", "devtools")))
    headsets.append(headset)
server = next((pid for pid in os.listdir("/proc") if pid.isdigit() and "fork-server" in read("/proc/%s/cmdline" % pid)), None)
environment = dict(item.split("=", 1) for item in open("/proc/%s/environ" % server).read().split("\0") if "=" in item) if server else {}
home = environment.get("HOME", os.path.expanduser("~"))
print(json.dumps(dict(adb=listed is not None, primary=read(home + "/.android/adbkey.pub"),
                      extra=[path for path in environment.get("ADB_VENDOR_KEYS", "").split(":") if path], headsets=headsets)))
"""


def adb_public_key(private_key):
    """The adb public key (android_pubkey_encode, base64) of the RSA private key file ``private_key``,
    and its MD5 colon-separated fingerprint as shown in a headset's USB debugging prompt."""
    blob = base64.b64decode(subprocess.run(["ssh-keygen", "-y", "-f", private_key], capture_output=True, text=True,
                                           check=True).stdout.split()[1])
    fields, at = [], 0
    while at < len(blob):
        size = int.from_bytes(blob[at:at + 4], "big")
        fields.append(blob[at + 4:at + 4 + size])
        at += 4 + size
    exponent, modulus = int.from_bytes(fields[1], "big"), int.from_bytes(fields[2], "big")
    words = (modulus.bit_length() + 31) // 32
    encoded = (words.to_bytes(4, "little") + ((-pow(modulus, -1, 1 << 32)) % (1 << 32)).to_bytes(4, "little")
               + modulus.to_bytes(words * 4, "little") + pow(2, words * 64, modulus).to_bytes(words * 4, "little")
               + exponent.to_bytes(4, "little"))
    public = base64.b64encode(encoded).decode()
    return public, adb_fingerprint(public)


def adb_fingerprint(public_key):
    """The fingerprint a headset's USB debugging prompt shows for the adb public key ``public_key`` (its first field)."""
    digest = hashlib.md5(base64.b64decode(public_key.split()[0])).hexdigest().upper()
    return ":".join(digest[at:at + 2] for at in range(0, len(digest), 2))


def vr_view(probe, site_key):
    """What the Node shows of the probe's answer: {state, headsets, keys}. keys: the adb server's prompt key first;
    the site's key (``site_key``, (public, fingerprint) or None) stands for its path."""
    keys = [dict(role="prompt", public=probe["primary"].split()[0], fingerprint=adb_fingerprint(probe["primary"]))] if probe["primary"] else []
    for path in probe["extra"]:
        if path.endswith("adbkey_rlark") and site_key:
            keys.append(dict(role="site", public=site_key[0], fingerprint=site_key[1]))
    headsets = probe["headsets"]
    state = ("none" if not headsets else "ready" if any(item["usb"] == "device" and item["browser"] for item in headsets)
             else next(word for word, found in (
                 ("unauthorized", any(item["usb"] == "unauthorized" for item in headsets)),
                 ("no_browser", any(item["usb"] == "device" for item in headsets)),
                 ("no_adb", not probe["adb"]), ("offline", True)) if found))
    return dict(state=state, headsets=headsets, keys=keys)


def watch_vr(orin, access_dir):
    """Every VR_SECONDS, the VR headsets on the Orin (VR_PROBE) on the Node as they change."""
    site_key = adb_public_key(access_dir + "/adb_key") if os.path.exists(access_dir + "/adb_key") else None
    shown = None
    while True:
        try:
            known, _ = orin.known()
            answer = known and orin.ssh(known, "python3 -c '%s'" % VR_PROBE)
            if not answer or answer.returncode:
                continue
            view = vr_view(json.loads(answer.stdout), site_key)
            if view == shown:
                continue
            orin.api("PATCH", "/api/v1/nodes/" + orin.node, {"metadata": {
                "labels": {VR_STATE: view["state"]}, "annotations": {VR: json.dumps(view)}}})
            if (shown or {}).get("state") != view["state"]:
                print("VR: %s %s" % (view["state"], ", ".join("%s %s %s" % (item["name"], item["serial"], item["usb"])
                                                             for item in view["headsets"])), flush=True)
            shown = view
        except Exception as error:  # the Orin or the cluster away: looked at again
            print("VR on the Orin: %s: %s" % (type(error).__name__, error), flush=True)
        finally:
            time.sleep(VR_SECONDS)
