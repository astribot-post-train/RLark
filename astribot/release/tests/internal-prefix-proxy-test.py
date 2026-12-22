"""Run the internal console listener on loopback with synthetic IAM users."""

from contextlib import ExitStack
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import os
from pathlib import Path
import queue
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import unittest
from uuid import uuid4


RELEASE = Path(__file__).resolve().parents[1]
SESSION = {"fixture-admin", "fixture-operator"}


def port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def iam_stub(calls, stack):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def handle_call(self):
            cookie = self.headers.get("Cookie", "")
            token = cookie.removeprefix("astribot_session=")
            original_uri = self.headers.get("X-Original-URI", "")
            calls.put((self.command, self.path, original_uri, token))
            status = 200
            headers = {}
            body = b'{"token":"fixture-admin","role":"admin","user":{"username":"fixture-admin"}}'
            if self.path.startswith("/internal/"):
                status = 204 if token in SESSION else 401
                if status == 204 and token == "fixture-operator":
                    headers["X-IAM-Route"] = "station-operator"
            elif self.path == "/api/iam/session":
                status = 204 if token in SESSION else 401
                body = b""
            elif self.path == "/api/iam/login":
                headers["Set-Cookie"] = "astribot_session=fixture-admin; Path=/; HttpOnly; SameSite=Lax"
            elif self.path == "/api/iam/logout":
                status, body = 204, b""
            else:
                status, body = 404, b"not found"
            self.send_response(status)
            for name, value in headers.items():
                self.send_header(name, value)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            if self.command != "HEAD" and body:
                self.wfile.write(body)

        do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = do_DELETE = handle_call

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    stack.callback(server.server_close)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    return f"http://127.0.0.1:{server.server_port}"


class InternalPrefixProxyTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        stack = ExitStack()
        cls.addClassCleanup(stack.close)
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        directory.chmod(0o755)
        cls.calls = queue.Queue()
        iam = iam_stub(cls.calls, stack)
        cls.console_port, cls.vendor_port, cls.public_port = port(), port(), port()
        binary = os.environ.get("NGINX_BINARY")
        prefix = str(directory) if binary else "/harness"
        command = [binary] if binary else [
            "docker", "run", "--rm", "--pull", "never", "--network", "host",
            "--volume", f"{directory}:{prefix}", "--entrypoint", "nginx", "nginx:1.29.1",
        ]
        root = directory / "html"
        (root / "assets").mkdir(parents=True)
        (root / "src/astribot/station-operator").mkdir(parents=True)
        (root / "index.html").write_text(
            '<meta name="rlark-web-base" content="/" />'
            '<script type="module" src="/assets/app.js"></script>'
            '<link rel="icon" href="/favicon.png" />'
        )
        (root / "login.html").write_text("synthetic login")
        (root / "assets/app.js").write_text("synthetic app")
        (root / "favicon.png").write_text("synthetic icon")
        (root / "src/astribot/station-operator/index.html").write_text(
            '<meta name="rlark-web-base" content="/" />'
            '<script type="module" src="/assets/operator.js"></script>'
        )
        shutil.copytree(RELEASE / "snippets", directory / "snippets")
        rendered = (RELEASE / "rlark-ui.nginx.conf").read_text()
        rendered = rendered.replace("${ASTRIBOT_IAM_URL}", iam)
        rendered = rendered.replace("${RLARK_GATEWAY_URL}", "http://127.0.0.1:9")
        rendered = rendered.replace("${STATION_OPERATOR_URL}", "http://127.0.0.1:9")
        rendered = rendered.replace("${NGINX_LOCAL_RESOLVERS}", "127.0.0.1")
        rendered = rendered.replace("listen 80;", f"listen 127.0.0.1:{cls.console_port};", 1)
        rendered = rendered.replace("listen 5141;", f"listen 127.0.0.1:{cls.vendor_port};", 1)
        rendered = rendered.replace("/usr/share/nginx/html", f"{prefix}/html")
        public = (RELEASE / "rlark-ui.public-server.nginx.conf").read_text()
        public = public.replace("${ASTRIBOT_IAM_URL}", iam)
        public = public.replace("${RLARK_GATEWAY_URL}", "http://127.0.0.1:9")
        public = public.replace("${STATION_OPERATOR_URL}", "http://127.0.0.1:9")
        public = public.replace("${NGINX_LOCAL_RESOLVERS}", "127.0.0.1")
        public = public.replace("listen 18081;", f"listen 127.0.0.1:{cls.public_port};", 1)
        public = public.replace("/usr/share/nginx/html", f"{prefix}/html")
        config = directory / "nginx.conf"
        config.write_text(
            f"error_log stderr notice; pid {prefix}/nginx.pid;\n"
            f"events {{}}\nhttp {{ include /etc/nginx/mime.types; access_log off;\n{rendered}\n{public}\n}}\n"
        )
        args = ["-c", f"{prefix}/nginx.conf", "-g", "daemon off;"]
        subprocess.run(command + args + ["-t"], check=True)
        if binary:
            process = subprocess.Popen(command + args)
            stack.callback(process.wait, 10)
            stack.callback(process.terminate)
        else:
            container = f"rlark-prefix-{uuid4().hex}"
            process = subprocess.Popen(command[:3] + ["--name", container] + command[3:] + args)
            stack.callback(process.wait, 10)
            stack.callback(
                subprocess.run,
                ["docker", "stop", "-t", "1", container],
                stdout=subprocess.DEVNULL,
                check=True,
            )
        cls.wait_for_listener(cls.console_port, process)
        cls.wait_for_listener(cls.vendor_port, process)
        cls.wait_for_listener(cls.public_port, process)

    @staticmethod
    def wait_for_listener(address_port, process):
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline and process.poll() is None:
            try:
                with socket.create_connection(("127.0.0.1", address_port), timeout=0.2):
                    return
            except OSError:
                time.sleep(0.05)
        raise RuntimeError(f"nginx failed to listen on loopback port {address_port}")

    def request(self, path, *, port=None, cookie="", method="GET"):
        connection = HTTPConnection("127.0.0.1", port or self.console_port, timeout=3)
        self.addCleanup(connection.close)
        headers = {"Host": f"127.0.0.1:{port or self.console_port}"}
        if cookie:
            headers["Cookie"] = cookie
        connection.request(method, path, headers=headers)
        response = connection.getresponse()
        result = response.status, response.getheader("Location"), ", ".join(response.headers.get_all("Set-Cookie", [])), response.read()
        connection.close()
        calls = []
        while not self.calls.empty():
            calls.append(self.calls.get_nowait())
        return *result, calls

    def test_prefix_and_legacy_pages_share_protected_shell(self):
        for path, base, asset, original in (
            ("/rlark/overview?tab=jobs", "/rlark", "/rlark/assets/app.js", "/overview?tab=jobs"),
            ("/overview?tab=jobs", "/", "/assets/app.js", "/overview?tab=jobs"),
        ):
            with self.subTest(path=path):
                status, _, _, body, calls = self.request(path, cookie="astribot_session=fixture-admin")
                self.assertEqual(status, 200)
                self.assertIn(f'content="{base}"'.encode(), body)
                self.assertIn(f'src="{asset}"'.encode(), body)
                self.assertEqual(calls[0][2], original)

    def test_anonymous_prefix_preserves_the_deep_link(self):
        status, location, _, _, calls = self.request("/rlark/jobs?sort=created")
        self.assertEqual((status, location), (302, "/rlark/login?next=/rlark/jobs?sort=created"))
        self.assertEqual(calls[0][2], "/jobs?sort=created")

    def test_prefix_login_and_api_use_the_prefixed_listener(self):
        status, _, cookie, body, calls = self.request("/rlark/login")
        self.assertEqual(status, 200)
        self.assertEqual(body, b"synthetic login")
        self.assertIn("astribot_session=; Path=/;", cookie)
        self.assertEqual(calls, [])

        status, _, _, _, calls = self.request(
            "/rlark/api/iam/session", cookie="astribot_session=fixture-admin"
        )
        self.assertEqual(status, 204)
        self.assertEqual(calls[0][1:3], ("/api/iam/session", ""))

    def test_a_logout_marks_the_account_switch_for_its_own_entry(self):
        for path, listener, scope in (
            ("/api/iam/", self.console_port, "/"),
            ("/rlark/api/iam/", self.console_port, "/"),
            ("/rlark/api/iam/", self.public_port, "/rlark/"),
        ):
            with self.subTest(path=path, scope=scope):
                _, _, cookie, _, _ = self.request(path + "logout", port=listener, method="POST")
                self.assertEqual(cookie, f"rlark_account_switch=1; Path={scope}; Max-Age=300; HttpOnly; SameSite=Lax")
                _, _, cookie, _, _ = self.request(path + "login", port=listener, method="POST")
                self.assertIn(f"rlark_account_switch=; Path={scope}; Max-Age=0; HttpOnly; SameSite=Lax", cookie)
                _, _, cookie, _, _ = self.request(path + "session", port=listener)
                self.assertNotIn("rlark_account_switch", cookie)

    def test_station_operator_shell_keeps_prefix_and_assets(self):
        status, _, _, body, calls = self.request(
            "/rlark/admin/stations", cookie="astribot_session=fixture-operator"
        )
        self.assertEqual(status, 200)
        self.assertIn(b'content="/rlark"', body)
        self.assertIn(b'src="/rlark/assets/operator.js"', body)
        self.assertEqual(calls[0][2], "/admin/stations")

    def test_native_login_remains_disabled_and_vendor_listener_is_unchanged(self):
        status, _, _, body, _ = self.request("/rlark/api/v1/auth/login")
        self.assertEqual(status, 403)
        self.assertIn(b"native_login_disabled", body)

        status, location, _, _, _ = self.request(
            "/10.254.1.8", port=self.vendor_port, cookie="astribot_session=fixture-admin"
        )
        self.assertEqual((status, location), (302, "/10.254.1.8/"))
        status, _, _, _, _ = self.request(
            "/rlark/", port=self.vendor_port, cookie="astribot_session=fixture-admin"
        )
        self.assertEqual(status, 404)


if __name__ == "__main__":
    unittest.main()
