"""The fake robot camera of smoke.sh, with the MJPEG stream of the robot's port 18891, and beside it the answer that
Fleet or RLark gives to who may watch. Its pictures are camera-*.jpg here."""
import glob
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

ROBOT = sys.argv[1]
PICTURES = [open(name, "rb").read() for name in sorted(glob.glob("camera-*.jpg"))]


class Camera(BaseHTTPRequestHandler):
    def do_GET(self):
        rate = int(parse_qs(urlparse(self.path).query)["fps"][0])
        self.send_response(200)
        self.send_header("Content-Type", "multipart/x-mixed-replace; boundary=s1ucamera")
        self.end_headers()
        while True:
            picture = PICTURES[int(time.time() * 30) % len(PICTURES)]
            self.wfile.write(b"--s1ucamera\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n%s\r\n" % (len(picture), picture))
            time.sleep(1 / rate)


class Judge(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"source": "%s"}' % ROBOT.encode())


threading.Thread(target=ThreadingHTTPServer(("127.0.0.1", 9100), Judge).serve_forever, daemon=True).start()
ThreadingHTTPServer((ROBOT, 18891), Camera).serve_forever()
