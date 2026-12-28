# The S1U robot Addon's services

The programs of the Addon `s1u-robot` (`astribot/s1u/`) keep a short contract in their module docstrings. This page
summarizes their current behaviour, contracts, and node profile settings; the code is the authority where the two differ.

## Power, pose, and Node link (`device/power_service.py`, `power.py`, `robot.py`, `monitor.py`, `desired_state.py`, `convergence.py`, `restart.py`, `pose.py`, `home_movement.py`, `desired_home.py`, `vendor_control.py`, `roll_call.py`, `roll_call_adapter.py`, `roll_call_record.py`, `node_link.py`, `operator_commands.py`, `host.py`, `threads.py`)

Exposes the vendor's three control actions (`std_srvs/SetBool` on the vendor's system monitor) as a Unix-socket service
(`S1U_SERVICE_SOCKET`) on every S1U x86, speaking ROS Noetic to `S1U_ROS_IP_ADDRESS`:

- `power_command`: motors on/off
- `driver_command`: `astribot_driver` start/stop
- `reboot_command`: motors off, Orin restarted, then x86 restarted

Safety checks live here because the vendor services return immediately without checking: the driver starts only on
powered motors; motors power off only after `S1U_DRIVER_STOP_SECONDS` since the driver was last seen running (so the
arms sink slowly first); motors power on again no sooner than `POWER_OFF_SECONDS` after going off. Operations never wait
for a Run holding or using the robot: lowering the desired state, a repair step, a maintenance lease, or a home/roll-call
command withholds the Run's claim from `/run/rlark/s1u/claim` so the device layer releases its session, acts, and
restores the claim afterward.

### Endpoints (Unix socket)

- `GET /power`: vendor state (`monitor`, `powered`, `driver`, `emergency_stop`, `ready`, `errors`, `warnings`,
  `power_level`, `driver_level`, `power_wait_s`, `driver_stop_wait_s`), `restart`, `desired`, `waiting`, `station`,
  `station_mark`, `calling`, `call_voice`, `call_reason`.
- `POST /power`: `{"action": "power_on"|"power_off"|"driver_on"|"driver_off"|"restart"|"bring_up"|"shut_down", "reason": "..."}` (`reason` is for the log).
  Returns `200`, `400`, `409 {reason, state}`, `503` (vendor service failed), or `504` (`bring_up`/`shut_down` timed out).
- `POST /pose`: home movement (`check` returning `{before}`, `start` with
  `before`, `stop`) and roll-call actions (`roll_call`, `roll_call_check`, `roll_call_status`, `roll_call_stop`).
  `Pose` drives the vendor control process on port `5143`, stops on any refusal, lost control/joints, or timeout, and
  enforces a quiet period after every stop.

### Node labels and annotations

- `rlark.io/robot-power`: desired state (`off | powered | ready`, optional `.timestamp`); defaults to `ready`.
- `rlark.io/power-desired`: desired state in force (becomes `ready` when a Run uses the robot via `bring_up`).
- `rlark.io/power-state`: `off | powered | ready | estop | fault | unknown`.
- `rlark.io/power`: JSON `{desired, used_by_a_run, state, waiting, recovered, errors, last_errors, warnings, restart, pose, pose_waiting, roll_call}`;
  `last_errors` are the codes a driver that falls at once fell on, while its next start waits.
- `rlark.io/robot-claim`: active Run holder, mirrored to `/run/rlark/s1u/claim`.
- `rlark.io/robot-restart` / `rlark.io/power.restart`: Run-requested driver or power restart, run once per `(id, holder)`.
- `station.rlark.io/operator-command-*`: one-shot operator power, hold-to-move, and pose-stop commands validated against
  the watched Node UID and guarded by `resourceVersion`-conditional patches.

### Convergence

`Convergence.step` runs on every state/Node change and every `LOOK_SECONDS`:

- Steps up automatically when desired is `powered`/`ready` and no estop/fault is active, using `pidfd` on the driver
  process to detect exits immediately and exponential backoff on failures.
- Steps down only on a lowering of desired state or under a held maintenance lease (`/run/rlark/s1u/maintenance`).
- Waits for the node tuner's first lease file after boot before powering on a robot.

## Cameras (`device/cameras.py`, `camera_frames.py`, `camera_http.py`, `camera_recovery.py`, `camera_ladder.py`, `camera_wiring.py`, `camera_orin.py`, `camera_reasons.py`, `camera_driver.py`, `camera_switch.py`, `body_observer.py`)

Subscribes raw (`rospy.AnyMsg`) to `/astribot_camera/<camera>/color_compress/compressed` for each view of the robot's
body (`rlark.io/robot-body`, `bodies.json`) and serves read-only HTTP on `S1U_NODE_ADDRESS:18891`:

- `GET /cameras`: overall state, per-view state/fps/age/ladder status/USB location.
- `GET /cameras/<view>.jpg`, `/cameras/<view>/stream?fps=N&scale=S&kbps=K`: raw JPEG or multipart stream (decoded only
  when `scale > 1` or for the wall).
- `GET /cameras/wall.jpg`, `/cameras/wall/stream?fps=N`: 640×360 2×2 grid of the four views.
- A stream ends once the view's last frame is over 5 s old (the wall's: once every view's is), and is refused with 503 then.
- `GET /body-state`: read-only body observer snapshot (`body_observer.py`).

### Health and recovery ladder

Each camera is `ok | slow | stale | absent`. If all cameras go silent simultaneously, `revive` asks the vendor monitor
to start the camera driver once. Cameras down for `SETTLE_SECONDS` climb `Recovery` (after `GRACE_SECONDS` at startup):

1. Restart the vendor camera driver (`/astribot_system_monitor/camera_control_command` False, 2 s, True) up to `RESTARTS`
   times with backoff; slow cameras get this step at most once per hour.
2. Ask the `orin` container over the shared directory (`S1U_CAMERA_DIRECTORY`) to reset the camera's USB device (and
   repower empty/wedged hub ports if needed), then restart the driver once more. A camera that re-enumerates under its
   reset counts as reset; one still absent while a hub port is connected to something that does not answer is reported
   as such (`UNANSWERING`), not as missing.
3. Mark the camera `stuck`, request Orin diagnostics (`CameraStuck` Event), and hand off to the repair pipeline. Cameras
   that stall again within `HEALTHY_SECONDS` of a USB reset are marked `stuck` immediately.

A wrist on the head's USB root port loses frames to the head's depth bursts, for seconds at a time and too briefly for
the ladder. `usb_advice` names the plugs to swap; once the wrist averages under `SHORT_FPS` over `MEAN_SECONDS` while the
head does not, it is `stuck` without any retry until the wiring changes.

The head's stream stops that `uvckeep.c` recovered cost a few frames each, which no frame rate shows. From one in the last
hour the head's `usb_advice` says so with what to check; from `LINK_STOPS` an hour the state is `degraded`. That is for
people to see: the repair pipeline and Fleet's admission act on `stuck` alone.

Stuck cameras leave stuck after streaming for `HEALTHY_SECONDS` (`recovering` until then) or moving to a different USB
port; while stuck, their driver or USB port is retried once per hour. Node state: label `rlark.io/camera-state` (`ok | recovering | degraded | stuck`)
and annotation `rlark.io/cameras`.

## Place (`device/place_tags.py`)

Each gripper bears the tag of the place the robot stands at (`GET /api/v1/place-tags`). Every 30 s the camera service looks
for them in the lower half of the head's picture, enlarged twice. One of the two is enough and they may be swapped;
tags of two places say nothing. A place seen in two looks in a row sets the label `rlark.io/place` (`2-3`). No motion
is made for it: at its table the head sees both hands. While the hands are out of view or the head camera is away the
label stays.

## H.264 (`device/camera_h264.py`)

The container `h264` serves `GET http://S1U_NODE_ADDRESS:18892/<view>/<quality>` to the Addon `video-relay`: fragmented
MP4, one frame a fragment, for as long as it is read. `small` is 640×360 at 10 frames a second and at most 500 kbit/s,
`hd` is 1280×720 at 15 and at most 2500; `wall` is `small` only.

- Each request runs one FFmpeg on the JPEG stream of port 18891, and nothing is encoded while nobody asks. A camera
  slower than the rate gives fewer frames, still with a keyframe a second.
- The video ends with that stream, 5 s after the camera's last frame. 503 when there is no picture to begin with.
- It runs on `S1U_DEVICE_CPUS` with at most 2 CPUs and 384 MiB, and a small CPU request, so that it yields to the other containers there. An encoder that fails or runs out of memory
  leaves the cameras' keeper (`video`) alone.

## Repair pipeline (`device/repair.py`, `repair_record.py`, `fault.py`, `limit_step.py`, `motors.py`)

Runs inside the power service to recover faults that camera recovery and power convergence did not clear:
`camera` (`camera-state=stuck`), `self-check` (`self-check-state=failed`), `hardware` (vendor error codes), `control`
(control process unresponsive), `limit` (joint past limit in driver log), and `driver` (driver failed to stay up).
A camera that is recovering or stuck accounts only for the self-check's cameras: what else its powered round failed on, such as
a driver that serves no joints (`驱动新订阅`), is a fault of its own, named in the cause, and gets the driver step.

Steps run once in order: `limit` (only for joint-limit faults: temporarily widen the limit of each joint past its own,
home, restore config), `driver`, `power`, `reboot`, and `call` (red lamp and voice until cleared or acknowledged). Each
step verifies after `MIN_VERIFY_SECONDS`..`VERIFY_SECONDS` (`REBOOT_VERIFY_SECONDS` after reboot), and is no repair while
the driver is not up. Steps that cannot help against the cause are passed over (`Repair.helping`):

| Cause | Steps |
|---|---|
| Only silent motors (codes `122B0C00`: board B, place C of the vendor's motor map, not a CAN port) | `call` |
| Only cameras that need hands (miswired, or connected and not answering) | `call` |
| Only cameras off the USB or without the vendor's service, or the control process gone | `reboot`, `call` |
| Only other stuck cameras | `driver`, `reboot`, `call` |
| Driver does not stay up | `power`, `reboot`, `call` |
| Other vendor error codes, failed self-check | `driver`, `power`, `reboot`, `call` |

The same kind of fault (`KINDS`) back within `REPEAT_SECONDS` (30 minutes) goes on after the step that last repaired it.
Back within `REPEAT_CALLED_SECONDS` (a day) of a pipeline whose steps ended in a call, it is called at once. Each kind is
remembered by itself, so a camera that shows by turns as stuck and as a failed self-check does not restart the steps.
A step's effect is not judged while the robot is not wanted ready and its driver is off: some errors show only under it.

A call names what to look at (`part`, also in `RepairCalled` and `call_reason`): the stuck cameras with their reasons, the
joints past their limits, the silent motors by joint from `/etc/astribot_config`. It takes up what is found later, and a
motor or joint found then is a `RepairCalled` event of its own; a silent motor found after the call was acknowledged calls
again. It ends after `CLEAR_SECONDS` without a fault, with the driver
running after hardware errors. A silent motor is called for once its code stood 3 s, and the driver stays off (also for a Run) until the desired state
is set again at RLark. A joint found past its limit while the robot is called still gets the `limit` step, once. That
step moves the robot: it waits while the Station is marked (`rlark.io/station-mark-set`), and is not begun out of an
acknowledged call, when someone may be at the robot.
 Steps wait only for maintenance leases
or emergency stop, never for a Run. After the reboot step the robot is kept down for up to `REBOOT_SECONDS`, until the
vendor's restart takes the x86 down. Robots not desired `ready` skip physical steps and go straight to `call`.

Node state: label `rlark.io/repair-state` (`idle | acting | verifying | waiting | repaired | called | acknowledged`),
annotation `rlark.io/repair`, per-step Events, and `S1U_REPAIR_LOG` on the host.

## Clock (`clock/clock.py`, `ntp.py`, `time_chain.py`)

Keeps the vendor's PTP time chain (`ptp4l` + `phc2sys`) tied to the site's SNTP source (`S1U_SITE_TIME_SOURCE`) by
trimming the NIC's hardware clock via `clock_adjtime` with a critically damped PI servo (`±500 ppm`, learned integral
persisted in `/state/clock-servo.json`).

- Exchanges slower than `ROUND_TRIP_SECONDS` are reported as `imprecise` and steer only by the offset proven beyond half
  the round trip.
- Offsets larger than `LOCKED_SECONDS` (past half the round trip) are stepped directly when the vendor driver is stopped
  and the robot is not marked `vendor` in `/run/rlark/in-use`.
- If multiple `phc2sys` writers exist (`contested`), trimming is zeroed and surplus `phc2sys`/`ptp4l` copies are ended
  with `SIGTERM` once per boot when idle.
- Serves NTP on `S1U_ROS_IP_ADDRESS:123` for the Orin's startup clock sync.
- Resets the hardware clock frequency to `0 ppm` on `SIGTERM` or when `S1U_NODE_WANTED=removed`.

Node state: label `rlark.io/clock-state` (`locked | slewing | imprecise | contested | no_source | unreachable | no_hardware_clock`),
annotation `rlark.io/clock-report`, and `/run/rlark/s1u/clock.json`.

## Orin keeper (`orin/orin.py`, `orin_ssh.py`, `orin_trust.py`, `orin_keys.py`, `orin_host.py`, `orin_payloads.py`, `orin_cameras.py`, `orin_vr.py`, `orin_release.py`, `remote/`)

Reconciles the robot's Orin every minute over SSH (`S1U_ORIN_IP_ADDRESS`) using the site secret at `/orin-access`
(`ssh_key`, `password`, optional `adb_key`). `orin.py` holds the pass, `orin_ssh.py` the login, `orin_trust.py` which
Orin is trusted, `orin_keys.py` its account's keys, `orin_host.py` what the Orin's system must have, `orin_payloads.py`
what it switches to under the lease; `remote/` and `camera_timestamps.py` run on the Orin:

- Trusts the Orin's SSH host key on first use and stores it on the Node (`s1u.rlark.io/orin-host-key`, cached in
  `/state/orin_trust.json`); a changed key halts reconciliation until confirmed (`s1u.rlark.io/orin-host-key-confirm`)
  or rotated by RLark (`rlark.io/entry-host-key`).
- Ensures `s1u-orin-uplink.service` (NAT/forwarding for the x86, also exported by `orin.py --uplink-setup`), NTP
  `/etc/hosts` entries, camera udev rules, the MAXN power mode (the camera pipeline runs on the Orin's CPUs; `nvpmodel -m 0 --force`
  under the tuner's maintenance lease, as a payload switch, since leaving some modes reboots the Orin), the camera timestamps (`camera_timestamps.py`, under the same lease, as it restarts the camera driver: each known vendor build of `libastribot_camera_lib.so` (three so far, each patched at its own offsets) patched to stamp each frame with the kernel's first-packet time on the wall clock, 57 ms earlier for the head's Femto Bolt, camera id 9; the head on the configuration the Addon's `headDepth` declares: `true` (default) our `rlark_head_color_depth.yaml` in `per_camera_config/` (the vendor's `head_depth_camera.yaml` is that on some robots and color-only UVC on others), color and depth through the Orbbec SDK (the Bolt's depth is computed by the SDK's depth engine on the Orin; UVC gives only raw data), publishing `/astribot_camera/head_rgbd/depth_image` and `depth_compress`, with the SDK's frame stamps for the head, which the patch does not reach; `false` the vendor's color-only UVC `head_depth_camera_color.yaml`, stamped by the patch; a changed `headDepth` switches every robot the same way; the wrists' RealSense D405 at 1280x720 color only, without the wrists' depth (the vendor driver runs every camera's capture and publish on the same two CPUs: with color and depth both at 1280x720 it falls behind and the kernel drops most wrist frames, color alone holds 30 fps; the D405 takes any color size while its depth does not stream), with sharpness 0, no sharpening in the camera (the vendor's 100 turns the sensor's noise into grain at 1280x720, where nothing averages it as the 640x360 scaling does; the vendor streams 640x360 color and depth), written from the vendor's camera list (`camera_config.yaml`, its two wrist depth entries left out), wrist color files (`per_camera_config/{left,right}_hand_camera_color.yaml`), `vendor_camera_config/realsense_D405.yaml` and the camera parameters the start scripts install (`astribot_scripts/camera_params/astribot_camera_parameter_{low,high}.json`: the driver takes the wrist color size from their `wrist_width`/`wrist_height`, the compress process from the color file, and one larger than the other locks the compress process up), all kept in `~/rl/camera-timestamps/`, the same way and under the same lease; applications read a wrist image's size and intrinsics from the image (the vendor calibrates the wrists at 640x360: scale by width) and there is no wrist depth; an application reading the wrists takes their frames and intrinsics at that size (the vendor calibrates them at 640x360, so they scale with the width); the head's stream keeper (`orin/uvckeep.c`, cross-built in the image, loaded into the driver by `LD_PRELOAD` in the vendor's start scripts `debug_{low,high}_camera.sh`: a USB transaction error past the host's retries fails every queued transfer of a stream, which the Orbbec SDK then drops for good; the library clears the endpoint's halt and submits them again, about 0.12 s and 4 frames instead of a driver restart, a depth frame cut short reading as no depth where it was lost; after 5 tries without a whole transfer, and before a stream's first whole frame, the SDK gets the errors and the cameras' ladder runs; the link stays bad, so every stop it was brought back from is a line of `/tmp/uvckeep.log`; the Addon's `headStreamKeeper: false` puts the vendor's start scripts back on every robot the same way as a changed `headDepth`); holding the camera container's driver lock it swaps the files, stops the driver, USB-resets the Bolt (it does not re-enumerate as a UVC device by itself after the Orbbec SDK) and waits for it, then lets the camera container start the driver once; the originals kept in `~/rl/camera-timestamps/` and restored on removal, with the driver started the vendor's way (`remote/start_vendor.sh`; the robot's return to its vendor runs the same programs, `orin.py --release-entry`); an unknown library is left alone; state `camera_timestamps` in `s1u.rlark.io/orin`), the vendor's accessory monitor (`acc_system_monitor.py`, which serves the camera driver's start and stop as `/astribot_system_monitor/camera_control_command`; the vendor starts it once, when the Orin boots and the x86's master answers, so an x86 restarted alone leaves it unknown to the new master: started again the vendor's way when the master answers without the service, after the process has had a minute to register, or ten minutes after boot when there is none), operator SSH keys, and the site `adb_key`; stops `S1U_ORIN_STOPPED` and
  comments out its launcher line; restarts `ptp4l`/`phc2sys` if missing.
- Places declared `orinPayloads` under `~/rl/<name>.<version>` and switches symlinks only when `/run/rlark/s1u/rollout`
  allows it; checks each payload's `install status` every pass.
- Handles camera USB reset, hub port repower, and diagnostics (`orin_cameras.py`) over `/camera`, writes each camera's USB place
  there every minute, the head's with its stream's stops in the last hour (`stops`), and probes VR headsets
  over the existing adb server socket (`orin_vr.py`, publishing `rlark.io/vr-state` and `rlark.io/vr`).

Node state: label `s1u.rlark.io/orin-state` (`ok | updating | no_access | unreachable | login_failed | identity_changed | payload_down | time_chain_down | failed | removing | removed`)
and annotation `s1u.rlark.io/orin`.

VR headsets on the Orin's USB are only observed, every 10 s: `rlark.io/vr-state` is `none | ready | unauthorized | no_browser |
offline | no_adb`, and `rlark.io/vr` holds each headset's name, serial, USB state, browser and debugging port, with the
public key the Orin's adb server offers it and its fingerprint. No Run, power step, or self-check reads them.

## Device layer, Station, and episode outbox (the Addon's `deviceImage`)

Present only when `deviceImage` is declared; the image comes from the application that uses the robots.

- `device` (`/device/start`) holds the robot's SDK connection and waits for `/run/rlark/s1u/robot.json`. A session that
  attaches to an unpowered robot has it powered through the power service. Its self-check runs every minute: without power the ROS
  master, the vendor monitor, and the cameras; with power, and whenever a session attaches, also joint feedback, driver faults,
  joints, and gripper. A failed check at attach refuses the session and names the item.
- `station` (`/device/start --station`) runs while a Run holds the robot (`/run/rlark/s1u/claim`): it asks
  `stationControlURL`, with the site token, how to join the Run, starts its Ray node and env worker, and marks the robot in
  use. It leaves when the claim changes or goes. Memory request 2 GiB, limit 4 GiB, its own 512 MiB `/dev/shm`, and 60 s
  to exit with the Pod.
- `episodes` (`/device/start --episodes`) belongs to no Run: it encodes each episode a session sealed, sends it to the Run's
  first data hop (the site's `fleet-episode-relay`) with the site token, and deletes it once that hop acknowledges it. It runs at
  idle priority, does not mark the robot in use, and what is unsent stays on disk for the next Pod.

## SSH keys

The gateway writes the keys of RLark's SSH key page into the Job Secret `robot-ssh-keys` (key `authorized_keys`, each line
commented `rlark-operator:<name>`). The tuner and the `orin` container put them into the x86's and the Orin's account every
round, replacing only the lines with that comment; a deleted key goes in the next round. Each robot publishes its own keys as
`rlark.io/ssh-keys` (x86) and `rlark.io/orin-ssh-keys` (Orin), which `GET /api/v1/robot-ssh` collects into JSON,
`ssh_config`, and `known_hosts`.

## Node tuner (`tuner/node_tuner.py`, `maintenance.py`, `restart_request.py`, `link_restart.py`, `node_report.py`, `node_profile.sh`, `node_spec.py`, `boot_report.py`)

Copies `node_profile.sh`, its `install` and `uninstall` (`node_install.sh`) and what that places (`node_status.sh` and `node_facts.sh`,
its `status` and `facts`/`ssh-keys`; `node_profile.env`, `bodies.json`, `host_cpus.py`, `boot_report.py`, the two `rlark-s1u-*.service`
boot units; `node_tuner.HOST_FILES`) to `/run/rlark/s1u`, runs `install` once and `apply`/`status` every minute inside the host namespaces via `nsenter`, and publishes:

- Profile state: label `rlark.io/node-profile-state` (`ok | drift | kubelet-restart-required | removed`) and annotation
  `rlark.io/node-profile-report`.
- Conformance and identity (`node_spec.py`): `rlark.io/node-conformance`, `rlark.io/node-conformance-report`, model/site/body
  fingerprints, `rlark.io/node-facts`, `rlark.io/node-spec`, `rlark.io/body-serial`, `s1u.rlark.io/body-parameters`,
  `rlark.io/images`, `rlark.io/ssh-keys`, `rlark.io/boot-report`, `rlark.io/self-check-state`, and `rlark.io/self-check`.
- Writes `/run/rlark/s1u/robot.json` (and `roll-call.json`) once the host CPUs follow the profile, starting the device layer.
- Coordinates one maintenance at a time (`maintenance.py`) via `/run/rlark/s1u/maintenance` (lowering the robot to `CEILING[kind]`):
  kubelet restart (`S1U_NODE_REBOOT=idle`), manual or operator restart (`restart_request.py`; `rlark.io/restart-request`,
  `station.rlark.io/operator-command-restart`; a manual request that is refused or fails is recorded as `failed` in
  `rlark.io/restart-request-state` and never begun again by itself), Orin payload switch, clock jump/repair, and offline `relink` reboot
  requests from `station-gateway` (`link_restart.py`). `S1U_NODE_ROLLOUT=paused` pauses non-requested/non-clock maintenance (`all` applies to
  every robot at once).

## Node profile (`tuner/node_profile.env`)

- `S1U_VENDOR_REALTIME_CPUS=3-5`: vendor-isolated CPUs (`isolcpus`) for EtherCAT `SCHED_FIFO` threads.
- `S1U_SDK_CPUS=6-9`, `S1U_SDK_PRIORITY=50`: dedicated P-cores for the SDK realtime threads (below driver priority 99).
- `S1U_HOST_CPUS=0-2,16-19`: non-realtime vendor and host services, leaving headroom so the driver's main loop never
  misses its heartbeat.
- `S1U_SYSTEM_CPU_SHARES=8192`, `S1U_VENDOR_CPU_SHARES=8192`, `S1U_SESSION_CPU_SHARES=64`: cgroup CPU shares prioritizing
  system and vendor units over interactive desktop/login sessions.
- `S1U_SCHEDULER_PERIOD_NS=6000000`, `S1U_SCHEDULER_SLICE_NS=750000`, `S1U_SCHEDULER_WAKEUP_NS=1000000`: CFS latency
  tunables with `HRTICK` so normal-priority driver threads holding controller locks are not preempted past the 20 ms
  heartbeat limit.
- `S1U_DEVICE_CPUS=10-15`, `S1U_KUBERNETES_CPUS=16-19`: static CPU manager split between the device layer Pod and
  Kubernetes/system Pods.
- `S1U_KUBERNETES_MEMORY_MIB=9216`, `S1U_EVICTION_MEMORY_MIB=512`: Pod memory ceiling and kubelet eviction headroom
  above the kernel OOM killer.
- `S1U_DRIVER_STOP_SECONDS=15`: minimum delay between stopping the driver and cutting motor power so the arms sink safely.
- `S1U_CPU_GOVERNOR=powersave`: uniform governor across all cores under the package TDP limit.
- `S1U_ROS_IP_ADDRESS=192.168.0.10`, `S1U_ORIN_IP_ADDRESS=192.168.0.11`, `S1U_ORIN_USER=astribot`: internal robot network
  and Orin account.
- `S1U_ORIN_NTP_NAMES`, `S1U_ORIN_CLIENTS`: NTP names redirected to the x86 on the Orin, and x86 accounts whose
  `known_hosts` track the Orin's host keys.
- `S1U_ORIN_STOPPED`, `S1U_ORIN_STOPPED_LAUNCHER`: vendor LED script stopped on the Orin to prevent leaked ROS nodes.
- `S1U_SITE_GATEWAY`, `S1U_IMAGE_REGISTRY`: site-local DNS names for management plane and image registry.
- `S1U_DISK_FREE_PERCENT=20`, `S1U_IMAGE_GC_HIGH_PERCENT=75`, `S1U_IMAGE_GC_LOW_PERCENT=65`,
  `S1U_IMAGE_GC_MAXIMUM_AGE=168h`: disk headroom and kubelet image GC thresholds.
- `S1U_LOCAL_PORTS=33334-33337,41001`: reserved local ports kept out of the ephemeral outgoing range.
