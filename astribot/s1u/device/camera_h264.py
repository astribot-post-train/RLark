"""The robot's cameras as H.264, a container of the Addon s1u-robot (h264): what the video relay (the Addon video-relay)
pulls, one request for each picture someone watches. Python 3.8.

HTTP on the node's address (S1U_NODE_ADDRESS), port PORT:
    GET /<view>/<quality>              fragmented MP4, a frame a fragment, for as long as it is read; wall is small only

Each request is one FFmpeg reading the camera service's JPEGs (camera_http.py). It ends when the reader leaves or that
stream ends, as it does for a camera that stopped; 503 when there is no picture to begin with.
"""
import os
import re
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import kube  # noqa: E402
from camera_recovery import VIEWS  # noqa: E402

PORT = 18892
QUALITIES = {"small": ("640:360", 10, 500), "hd": ("1280:720", 15, 2500)}  # size, frames a second, kbit/s at most


def encoder_command(source, quality):
    """FFmpeg's command: the JPEGs of ``source``, each stamped with its arrival, as they come. Keyframes are forced by
    time as well as by count, so that a camera slower than its rate still gives one a second. Without skip_trailer the
    muxer would keep an index of every frame for the end of the file, which never comes."""
    size, fps, kbps = QUALITIES[quality]
    return ["ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error",
            "-fflags", "nobuffer", "-probesize", "32", "-analyzeduration", "0", "-use_wallclock_as_timestamps", "1",
            "-f", "mpjpeg", "-i", "%s?fps=%d" % (source, fps),
            "-an", "-vf", "scale=" + size, "-fps_mode", "passthrough", "-enc_time_base", "demux",
            "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "baseline", "-pix_fmt", "yuv420p",
            "-threads", "2", "-b:v", "%dk" % kbps, "-maxrate", "%dk" % kbps, "-bufsize", "%dk" % (kbps // 2),
            "-g", str(fps), "-force_key_frames", "expr:gte(t,n_forced*1)", "-bf", "0",
            "-f", "mp4", "-movflags", "empty_moov+default_base_moof+frag_every_frame+skip_trailer", "-flush_packets", "1", "pipe:1"]


class VideoHandler(BaseHTTPRequestHandler):
    """The port's requests; handler() gives it where the cameras are."""

    def setup(self):
        super().setup()
        self.connection.settimeout(10)  # a reader that stopped reading is let go

    def log_message(self, *arguments):
        pass

    def do_GET(self):
        match = re.fullmatch(r"/(%s|wall)/(small|hd)" % "|".join(VIEWS), self.path)
        if not match or self.path == "/wall/hd":
            return self.send_error(404)
        view, quality = match.groups()
        command = encoder_command("%s/cameras/%s/stream" % (self.cameras, view), quality)
        with subprocess.Popen(command, stdout=subprocess.PIPE) as encoder:
            try:
                data = encoder.stdout.read1(65536)
                if not data:
                    return self.send_error(503, "no picture of " + view)
                self.send_response(200)
                self.send_header("Content-Type", "video/mp4")
                self.end_headers()
                while data:
                    self.wfile.write(data)
                    data = encoder.stdout.read1(65536)
            except OSError:
                pass  # the reader left
            finally:
                encoder.kill()


def handler(cameras):
    return type("Handler", (VideoHandler,), dict(cameras=cameras))


def main():
    # On the device layer's CPUs, FFmpeg with it.
    os.sched_setaffinity(0, kube.cpus(kube.profile(os.environ["S1U_NODE_PROFILE"])["S1U_DEVICE_CPUS"]))
    address = os.environ["S1U_NODE_ADDRESS"]
    print("H.264 of the cameras on %s:%d" % (address, PORT), flush=True)
    ThreadingHTTPServer((address, PORT), handler("http://%s:18891" % address)).serve_forever()


if __name__ == "__main__":
    main()
