"""Office /fleet/ proxy on loopback. Stubs stand in for IAM and the Dashboard; nothing dials the office network."""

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
UPSTREAM = "http://fleet-dashboard.rlark.internal:33334"
OFFICE = "192.168.60.173"
SESSION = "astribot_session=ok"
STRIPPED = (
    "authorization",
    "x-fleet-run-identifier",
    "x-fleet-run-secret",
    "x-fleet-public-proxy",
    "forwarded",
    "x-forwarded-for",
    "x-forwarded-host",
    "x-forwarded-port",
    "x-forwarded-prefix",
    "x-forwarded-proto",
    "x-forwarded-server",
    "x-real-ip",
)


def port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def stub(role, calls, stack):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def handle_call(self):
            headers = self.headers
            body = self.rfile.read(int(headers.get("Content-Length", 0)))
            calls.put((role, self.command, self.path, {name.lower(): value for name, value in headers.items()}, body))
            status = 200
            payload = b"dashboard" if role == "dashboard" else b""
            if role == "iam":
                cookie = headers.get("Cookie", "")
                if self.path == "/api/iam/session":
                    status = 204 if cookie == SESSION else 401
                    payload = b""
                elif self.path == "/internal/admit":
                    status = 204 if cookie == SESSION else 401
                    payload = b""
                else:
                    status = 404
                    payload = b""
            if role == "dashboard" and "deny=1" in self.path:
                status = 401
                payload = b"denied"
            self.send_response(status)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            if self.command != "HEAD" and payload:
                self.wfile.write(payload)

        do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = do_DELETE = handle_call

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    stack.callback(server.server_close)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    return f"http://127.0.0.1:{server.server_port}"


class InternalFleetProxyTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        stack = ExitStack()
        cls.addClassCleanup(stack.close)
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        directory.chmod(0o755)
        cls.calls = queue.Queue()
        shutil.copytree(RELEASE / "snippets", directory / "snippets")
        source = (RELEASE / "rlark-ui.nginx.conf").read_text()
        public_server = (RELEASE / "rlark-ui.public-server.nginx.conf").read_text()
        if source.count(UPSTREAM) != 1 or ":20005" in source or "10.254.240.1:33334" in source:
            raise AssertionError("the office Fleet upstream must be the site Dashboard name, once")
        dashboard = stub("dashboard", cls.calls, stack)
        values = {
            "ASTRIBOT_IAM_URL": stub("iam", cls.calls, stack),
            "RLARK_GATEWAY_URL": stub("gateway", cls.calls, stack),
            "STATION_OPERATOR_URL": "http://127.0.0.1:9",
            "NGINX_LOCAL_RESOLVERS": "127.0.0.1",
        }
        cls.port, vendor, public_port = port(), port(), port()
        binary = os.environ.get("NGINX_BINARY")
        prefix = str(directory) if binary else "/harness"
        command = [binary] if binary else [
            "docker", "run", "--rm", "--pull", "never", "--network", "host",
            "--volume", f"{directory}:{prefix}",
            "--entrypoint", "nginx",
            "nginx:1.29.1",
        ]
        (directory / "index.html").write_text("console")
        rendered = source.replace(UPSTREAM, dashboard)
        rendered_public = public_server
        for name, value in values.items():
            rendered = rendered.replace("${" + name + "}", value)
            rendered_public = rendered_public.replace("${" + name + "}", value)
        rendered = rendered.replace("listen 80;", f"listen 127.0.0.1:{cls.port};", 1)
        rendered_public = rendered_public.replace("listen 18081;", f"listen 127.0.0.1:{public_port};", 1)
        rendered = rendered.replace("listen 5141;", f"listen 127.0.0.1:{vendor};", 1)
        rendered = rendered.replace("/usr/share/nginx/html", prefix)
        rendered_public = rendered_public.replace("/usr/share/nginx/html", prefix)
        (directory / "nginx.conf").write_text(
            f"error_log stderr notice; pid {prefix}/nginx.pid;\n"
            f"events {{}}\nhttp {{\n  access_log off;\n{rendered}\n{rendered_public}\n}}\n"
        )
        args = ["-c", f"{prefix}/nginx.conf", "-g", "daemon off;"]
        subprocess.run(command + args + ["-t"], check=True)
        if binary:
            proc = subprocess.Popen(command + args)
            stack.callback(proc.wait, 10)
            stack.callback(proc.terminate)
        else:
            container = f"rlark-fleet-{uuid4().hex}"
            proc = subprocess.Popen(command[:3] + ["--name", container] + command[3:] + args)
            stack.callback(proc.wait, 10)
            stack.callback(subprocess.run, ["docker", "stop", "-t", "1", container],
                           stdout=subprocess.DEVNULL, check=True)
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline and proc.poll() is None:
            try:
                with socket.create_connection(("127.0.0.1", cls.port), timeout=0.2):
                    return
            except OSError:
                time.sleep(0.05)
        raise RuntimeError(f"nginx failed to listen on loopback port {cls.port}")

    def request(self, method, path, host=OFFICE, body=None, **headers):
        conn = HTTPConnection("127.0.0.1", self.port, timeout=3)
        self.addCleanup(conn.close)
        conn.request(method, path, body, {"Host": host, **headers})
        response = conn.getresponse()
        result = response.status, response.getheader("Location"), response.read()
        conn.close()
        calls = []
        while not self.calls.empty():
            calls.append(self.calls.get_nowait())
        return *result, calls

    def test_anonymous_fleet_enters_rlark_login(self):
        for path, target in (
            ("/fleet/", "/login?next=/fleet/"),
            ("/fleet/login", "/login?next=/fleet/"),
            ("/fleet/login?next=/fleet/", "/login?next=/fleet/"),
            ("/fleet/data?task=a&b=1", "/login?next=/fleet/data?task=a&b=1"),
            ("/fleet/login?next=/fleet/data?task=a&b=1", "/login?next=/fleet/data?task=a&b=1"),
        ):
            with self.subTest(path=path):
                status, location, _, calls = self.request("GET", path)
                self.assertEqual((status, location), (302, target))
                self.assertEqual([call[0] for call in calls], [] if path.startswith("/fleet/login") else ["iam"])
                self.assertNotIn("dashboard", [call[0] for call in calls])
                if calls:
                    self.assertEqual(calls[0][:3], ("iam", "GET", "/api/iam/session"))

    def test_exact_fleet_normalizes_without_swallowing_neighbors(self):
        status, location, _, calls = self.request("GET", "/fleet")
        self.assertEqual((status, location, calls), (302, "/fleet/", []))
        status, location, _, calls = self.request("GET", "/fleet?task=a")
        self.assertEqual((status, location, calls), (302, "/fleet/?task=a", []))
        status, location, body, calls = self.request("GET", "/fleet-extra", Cookie=SESSION)
        self.assertEqual((status, location, body), (200, None, b"console"))
        self.assertNotIn("dashboard", [call[0] for call in calls])

    def test_wrong_host_and_external_next_are_rejected(self):
        for host in ("192.168.60.174", "192.168.60.173.evil.com", "localhost"):
            for path in ("/fleet", "/fleet/", "/fleet/login", "/fleet/data?task=a"):
                with self.subTest(host=host, path=path):
                    status, location, _, calls = self.request("GET", path, host=host)
                    self.assertEqual((status, location, calls), (404, None, []))
        status, location, _, calls = self.request("GET", "/fleet/", host="192.168.60.173:80")
        self.assertEqual(status, 302)
        self.assertEqual(location, "/login?next=/fleet/")
        for path in (
            "/fleet/login?next=https://evil.example/fleet/",
            "/fleet/login?next=//evil.example/fleet/",
            "/fleet/login?next=/admin",
            "/fleet/login?next=/fleet-extra",
            "/fleet/login?next=/fleet/../admin",
            "/fleet/login?next=/fleet/%2e%2e/admin",
            "/fleet/login?next=/fleet/login",
            "/fleet/login?next=",
            "/fleet/login?other=1&next=/fleet/",
            "/fleet/login?next=%2Ffleet%2F",
        ):
            with self.subTest(path=path):
                status, location, _, calls = self.request("GET", path)
                self.assertEqual(status, 400, path)
                self.assertIsNone(location)
                self.assertEqual(calls, [])

    def test_session_proxies_page_api_and_websocket_without_client_auth(self):
        headers = {
            "Cookie": SESSION,
            "Origin": f"http://{OFFICE}",
            "Authorization": "Bearer stolen",
            "X-Fleet-Run-Identifier": "run-1",
            "X-Fleet-Run-Secret": "secret-1",
            "X-Fleet-Public-Proxy": "1",
            "Forwarded": "for=1.2.3.4",
            "X-Forwarded-For": "1.2.3.4",
            "X-Forwarded-Host": "evil.example",
            "X-Forwarded-Port": "444",
            "X-Forwarded-Prefix": "/client",
            "X-Forwarded-Proto": "https",
            "X-Forwarded-Server": "evil.example",
            "X-Real-IP": "1.2.3.4",
        }
        cases = (
            ("GET", "/fleet/", None),
            ("POST", "/fleet/api/jobs?task=a", b'{"ok":true}'),
            ("GET", "/fleet/ws", None),
        )
        for method, path, body in cases:
            extra = {"Upgrade": "websocket", "Connection": "Upgrade"} if path.endswith("/ws") else {}
            with self.subTest(method=method, path=path):
                status, location, payload, calls = self.request(method, path, body=body, **headers, **extra)
                self.assertEqual((status, location, payload), (200, None, b"dashboard"))
                iam, dashboard = calls
                self.assertEqual(iam[:3], ("iam", "GET", "/api/iam/session"))
                self.assertEqual(iam[3].get("cookie"), SESSION)
                self.assertNotIn("authorization", iam[3])
                self.assertNotIn("upgrade", iam[3])
                self.assertEqual(dashboard[:3], ("dashboard", method, path))
                self.assertEqual(dashboard[3].get("host"), OFFICE)
                self.assertEqual(dashboard[3].get("origin"), f"http://{OFFICE}")
                self.assertEqual(dashboard[3].get("cookie"), SESSION)
                for name in STRIPPED:
                    self.assertNotIn(name, dashboard[3], name)
                if path.endswith("/ws"):
                    self.assertEqual(dashboard[3].get("upgrade"), "websocket")
                    self.assertEqual(dashboard[3].get("connection"), "upgrade")
                else:
                    self.assertEqual(dashboard[4], b"" if body is None else body)

    def test_dashboard_denial_is_not_turned_into_login(self):
        status, location, body, calls = self.request("GET", "/fleet/?deny=1", Cookie=SESSION)
        self.assertEqual((status, location, body), (401, None, b"denied"))
        self.assertEqual([call[0] for call in calls], ["iam", "dashboard"])

    def test_native_login_stays_disabled(self):
        status, location, body, calls = self.request("POST", "/api/v1/auth/login", body=b"{}")
        self.assertEqual(status, 403)
        self.assertIsNone(location)
        self.assertIn(b"native_login_disabled", body)
        self.assertEqual(calls, [])


if __name__ == "__main__":
    unittest.main()
