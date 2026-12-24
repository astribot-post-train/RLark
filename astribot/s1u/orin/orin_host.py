"""What the Orin's own system must have (orin.py): the x86's uplink, the vendor's time chain and accessory monitor running,
the NTP names, the cameras' USB rule. Each is read in one probe (remote/orin_facts.sh) and set only where it differs."""
import hashlib
from pathlib import Path

import camera_timestamps
import orin_cameras
from orin_ssh import said

HERE = Path(__file__).resolve().parent
HOST = "/host"  # the host's /run/rlark/s1u, the node profile's state
UPLINK = "s1u-orin-uplink.service"
CAMERA_RULE = "/etc/udev/rules.d/70-s1u-camera.rules"
# The vendor starts its accessory monitor once, when the Orin boots and the x86's master answers: an x86 that restarts
# alone leaves it running but unknown to the new master, and the camera driver can no longer be started. It is given
# this long to register itself, or this long after the Orin's boot to be started, before RLark starts it again.
MONITOR_REGISTERS_SECONDS, MONITOR_STARTS_SECONDS = 60, 600


def uplink_setup():
    """The shell script that places the x86's uplink on an Orin, made of the unit and nothing else: what each pass
    runs, and what RLark hands to a new robot's Orin when it first joins (the S1U NodeClass's uplink.setup, the Addon's
    bootstrap/orin-uplink.sh, which ``orin.py --uplink-setup`` prints). Run as root, any number of times."""
    unit = (HERE / UPLINK).read_text()
    return """#!/bin/sh
# s1u-orin-uplink {digest}: generated from extensions/s1u/orin/{name} (orin.py --uplink-setup).
set -eu
unit=/etc/systemd/system/{name}
new=$(mktemp)
cat > "$new" <<'S1U_ORIN_UPLINK'
{unit}S1U_ORIN_UPLINK
if ! cmp -s "$new" "$unit"; then
  install -m 644 "$new" "$unit"
  systemctl daemon-reload
  systemctl restart {name}
fi
rm -f "$new"
systemctl enable --quiet {name}
# Stopped, or forwarding switched off since: started again (its rules are added only where missing).
[ "$(systemctl is-active {name})" = active ] && [ "$(cat /proc/sys/net/ipv4/ip_forward)" = 1 ] \\
  || systemctl restart {name}
""".format(digest=hashlib.sha256(unit.encode()).hexdigest()[:16], name=UPLINK, unit=unit)


def keep_host(orin, key, result):
    """The Orin's facts into ``result`` and onto the host, and its system set where it differs: the steps taken."""
    done = orin.login.run(key, "remote/orin_facts.sh", UPLINK, CAMERA_RULE, orin.robot_address)
    if done.returncode:
        raise RuntimeError("the Orin's facts are not read: %s" % said(done))
    lines = done.stdout.decode(errors="replace").splitlines()
    read = dict(line.split("=", 1) for line in lines if "=" in line)
    tell_host(read)
    result.update(facts(read, orin.head, orin.uvckeep))
    return [*start_time_chain(orin, key, result["time_chain_down"].split()),
            *start_accessory_monitor(orin, key, read),
            *place_uplink(orin, key, read),
            *place_ntp_hosts(orin, key, read),
            *place_camera_rule(orin, key, read)]


def tell_host(read):
    """The Orin's host keys and addresses for the node profile's rules (node_profile.sh)."""
    host_keys = read["host_keys"].strip(",")
    if host_keys:  # none read is no keys, not an empty record of them
        Path(HOST + "/orin_host_keys").write_text(host_keys.replace(",", "\n") + "\n")
    Path(HOST + "/orin_addresses").write_text(read["addresses"] + "\n")


def facts(read, head, uvckeep):
    """The state's fields the probe answers."""
    down = read["time_chain"]
    log = "%s; NTP step: %s" % (read["time_chain_log"], read["time_chain_ntp"])
    return dict(
        vendor_ros=read["vendor_ros"],
        versions=dict(camera_driver=read["camera_driver"], head_firmware=read["head_firmware"]),
        time_chain_running=read["time_chain_running"], time_chain_down=down, time_chain_log=log if down else "",
        uplink_addresses=read["addresses"].split(), power_mode=read["power_mode"],
        camera_timestamps=camera_files_state(read["camera_library"], head, uvckeep))


def camera_files_state(fact, head, uvckeep):
    """patched: the library, the head's configuration, the wrists' size and the stream keeper (``uvckeep``) are
    all as camera_timestamps.py leaves them; vendor: they are not yet, on a library it knows. ``fact``: "MD5
    HEAD_CONFIGURATION WRIST_SIZE KEEPER_MD5" as far as read."""
    library, *others = fact.split() or [""]
    keeper = [hashlib.md5(uvckeep).hexdigest()] if uvckeep else []
    if library in camera_timestamps.PATCHED and others == [head, camera_timestamps.WRIST] + keeper:
        return "patched"
    if library in camera_timestamps.BUILDS or library in camera_timestamps.PATCHED:
        return "vendor"
    return "unknown library %s" % library


def start_time_chain(orin, key, down):
    """Started as the vendor's script starts them, on the interface towards the x86."""
    if not down:
        return []
    device = "$(ip route get %s | grep -o 'dev [^ ]*' | cut -d' ' -f2)" % orin.robot_address
    commands = dict(ptp4l="ptp4l -i %s -s -m -H --tx_timestamp_timeout 100" % device,
                    phc2sys="phc2sys -s %s -c CLOCK_REALTIME -w -m -S 1.0" % device)
    start = "sh -c \"setsid nohup %s > /tmp/s1u-%s.log 2>&1 < /dev/null &\""
    steps = [orin.login.sudo(key, start % (commands[name], name)) for name in down]
    print("The Orin's time chain started: %s" % " ".join(down), flush=True)
    return steps


def start_accessory_monitor(orin, key, read):
    registered, age, uptime = read["accessory_monitor"].split()
    age, uptime = int(age), int(uptime)
    overdue = age >= MONITOR_REGISTERS_SECONDS or age < 0 and uptime >= MONITOR_STARTS_SECONDS
    if registered != "unregistered" or not overdue:
        return []
    step = orin.login.run(key, "remote/accessory_monitor.sh", orin.login.address, orin.robot_address)
    print("The vendor's accessory monitor started again: unknown to the x86's master (process age %ss)" % age, flush=True)
    return [step]


def place_uplink(orin, key, read):
    if (read["unit"] == hashlib.sha256((HERE / UPLINK).read_bytes()).hexdigest()
            and read["active"] == "active" and read["forwarding"] == "1"):
        return []
    steps = [orin.login.upload(key, "~/rl/.s1u-orin-uplink.sh", uplink_setup().encode()),
             orin.login.sudo(key, "sh -c 'sh ~%s/rl/.s1u-orin-uplink.sh'" % orin.login.user)]
    print("The x86's uplink placed and started on the Orin", flush=True)
    return steps


def place_ntp_hosts(orin, key, read):
    """Ours replaced whole, the vendor's lines of /etc/hosts left as they are."""
    if read["ntp_hosts"] == orin.ntp_hosts.replace("\n", "|"):
        return []
    return [orin.login.upload(key, "~/rl/.s1u-ntp-hosts", orin.ntp_hosts.encode()),
            orin.login.sudo(key, "sh -c \"sed -i '/ # s1u-robot$/d' /etc/hosts && cat ~%s/rl/.s1u-ntp-hosts >> /etc/hosts\""
                            % orin.login.user)]


def place_camera_rule(orin, key, read):
    """The cameras' USB devices are the account's."""
    uid = orin.login.ssh(key, "id -u").stdout.decode().strip()
    rules = ['SUBSYSTEM=="usb", ATTR{idVendor}=="%s", OWNER="%s", MODE="0660"' % (vendor, uid)
             for vendor in orin_cameras.CAMERA_VENDORS]
    if read["camera"] == " ".join(rules):  # as read: the file's lines on one
        return []
    place = ["install -m 644 ~%s/rl/.s1u-camera.rules %s" % (orin.login.user, CAMERA_RULE), "udevadm control --reload-rules"]
    place += ["udevadm trigger --subsystem-match=usb --attr-match=idVendor=%s" % vendor for vendor in orin_cameras.CAMERA_VENDORS]
    # Taken out again when udev did not take it: the next pass sees no rule and tries again.
    return [orin.login.upload(key, "~/rl/.s1u-camera.rules", "".join(rule + "\n" for rule in rules).encode()),
            orin.login.sudo(key, "sh -c '%s || { rm -f %s; exit 1; }'" % (" && ".join(place), CAMERA_RULE))]
