#!/usr/bin/env bash
# The whole way of a picture without a robot: a fake camera, the robot's encoder, the relay beside it and the one in
# the cloud, in a network namespace of their own. Needs Go, ffmpeg 8 or later (as in the robot's image: 7 times the
# frames wrongly) with libx264, Python and Node 22.
# ROBOT_SERVER is the command that serves the robot's H.264 port; the default is the s1u-robot Addon's.
set -euo pipefail
here="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
if [ -z "${SMOKE_DIR:-}" ]; then
  SMOKE_DIR="$(mktemp -d)"
  export SMOKE_DIR
  trap 'rm -rf "$SMOKE_DIR"' EXIT
  (cd "$here/../../../apps/rlark" && go build -o "$SMOKE_DIR/rlark-tools" ./cmd/rlark-tools)
  # --kill-child and the PID namespace: whatever happens, nothing of the trial outlives it.
  unshare --user --map-root-user --net --pid --fork --kill-child --mount-proc bash "${BASH_SOURCE[0]}"
  exit
fi
cd "$SMOKE_DIR"
fail() { echo "FAILED: $*"; tail -n 20 ./*.log; exit 1; }
encoders() { pgrep -xc ffmpeg || true; }

ip link set lo up
export S1U_NODE_ADDRESS=127.0.0.11 S1U_NODE_PROFILE="$SMOKE_DIR/node_profile.env"
echo "S1U_DEVICE_CPUS=0-$(($(nproc) - 1))" > "$S1U_NODE_PROFILE"
ffmpeg -loglevel error -f lavfi -i testsrc2=size=1280x720:rate=30 -frames:v 30 -q:v 5 'camera-%02d.jpg'
python3 "$here/camera.py" "$S1U_NODE_ADDRESS" > camera.log 2>&1 & camera=$!
${ROBOT_SERVER:-python3 "$here/../../s1u/device/camera_h264.py"} > robot.log 2>&1 &
judge="--fleet-origin=http://127.0.0.1:9100 --rlark-origin=http://127.0.0.1:9100"
./rlark-tools video-relay --listen=127.0.0.1:8890 --reader=127.0.0.1 $judge > office.log 2>&1 &
./rlark-tools video-relay --listen=127.0.0.2:8890 --upstream=ws://127.0.0.1:8890 --viewer-rate=20mbit $judge > cloud.log 2>&1 &
sleep 2

# Two viewers outside ask for hd and get the one small stream.
node "$here/viewer.mjs" 127.0.0.2:8890 hd 8 a.mp4 & first=$!
node "$here/viewer.mjs" 127.0.0.2:8890 small 8 b.mp4 > /dev/null || fail "the second viewer"
[ "$(encoders)" = 1 ] || fail "$(encoders) encoders for two viewers of one camera"
wait $first || fail "the first viewer"
read -r size frames < <(ffprobe -v error -count_frames -show_entries stream=width,height,nb_read_frames -of csv=p=0 a.mp4 | awk -F, '{ print $1 "x" $2, $3 }')
[ "$size" = 640x360 ] && [ "$frames" -ge 60 ] || fail "$frames frames of $size in 8 s"
errors="$(ffmpeg -v error -i a.mp4 -f null - 2>&1)"
[ -z "$errors" ] || fail "the video does not decode: $errors"
echo "outside: $frames frames of $size in 8 s, all decoded"

sleep 25
[ "$(encoders)" = 0 ] || fail "an encoder is left 25 s after the last viewer"
echo "nobody watching: no encoder left"

node "$here/viewer.mjs" 127.0.0.2:8890 small 30 c.mp4 > ended & third=$!
sleep 4
kill -KILL "$camera" # what unshare --fork starts ignores TERM
wait $third || fail "the third viewer"
grep '^ended 4503' ended || fail "the camera stopped and the viewer was told: $(cat ended)"
echo "video relay: passed"
