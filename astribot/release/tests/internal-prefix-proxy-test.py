"""Run the internal console listener on loopback with synthetic IAM users."""

from contextlib import ExitStack
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler
from pathlib import Path
import queue
import shutil
import tempfile
import unittest

from loopback import RELEASE, console_servers, nginx_path, port, serve, start_nginx

SESSION = {"fixture-admin", "fixture-operator"}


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

    return serve(Handler, stack)


def robot_stub(calls, stack):
    """A robot's vendor page, its WebSocket's port and the Gateway: records what each request brings along."""
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def handle_call(self):
            calls.put((self.command, self.path, self.headers))
            body = b'fetch("/status")'
            self.send_response(200)
            self.send_header("Content-Type", "application/javascript")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        do_GET = do_POST = handle_call

    return serve(Handler, stack)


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
        prefix = nginx_path(directory)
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
        cls.robot_calls = queue.Queue()
        robot = robot_stub(cls.robot_calls, stack)
        values = {
            "ASTRIBOT_IAM_URL": iam,
            "RLARK_GATEWAY_URL": robot,
            "STATION_OPERATOR_URL": "http://127.0.0.1:9",
            "NGINX_LOCAL_RESOLVERS": "127.0.0.1",
        }
        listeners = {80: cls.console_port, 5141: cls.vendor_port, 18081: cls.public_port}
        servers = console_servers(values, listeners, f"{prefix}/html")
        servers = servers.replace("http://$robot:5141", "$gateway").replace("http://$robot:5143", "$gateway")
        start_nginx(directory, servers, listeners.values(), stack)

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

    def test_a_page_needs_a_session_and_keeps_its_address(self):
        status, _, _, body, calls = self.request("/overview?tab=jobs", cookie="astribot_session=fixture-admin")
        self.assertEqual(status, 200)
        self.assertIn(b'content="/"', body)
        self.assertIn(b'src="/assets/app.js"', body)
        self.assertEqual(calls[0][2], "/overview?tab=jobs")

        status, location, _, _, calls = self.request("/jobs?sort=created")
        self.assertEqual((status, location), (302, "/login?next=/jobs?sort=created"))
        self.assertEqual(calls[0][2], "/jobs?sort=created")

    def test_a_prefixed_page_leads_to_the_page(self):
        for path, target in (
            ("/rlark", "/"),
            ("/rlark/?lang=zh", "/?lang=zh"),
            ("/rlark/login", "/login"),
            ("/rlark/admin/stations?hardware=north%2Fr01", "/admin/stations?hardware=north%2Fr01"),
            ("/rlark//evil.example/", "/evil.example/"),
            ("/rlark/%2Fevil.example/", "/evil.example/"),
            ("/rlark/%0d%0aX-Injected:1", "/%0D%0AX-Injected:1"),
        ):
            with self.subTest(path=path):
                status, location, _, _, calls = self.request(path)
                self.assertEqual((status, location, calls), (302, target, []))
        for path in ("/rlark/%5Cevil.example/", "/rlark/\\evil.example/"):
            with self.subTest(path=path):
                status, location, _, _, calls = self.request(path)
                self.assertEqual((status, location, calls), (404, None, []))

    def test_sign_in_page_and_prefixed_api(self):
        status, _, cookie, body, calls = self.request("/login")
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

    def test_station_operator_shell_and_assets(self):
        status, _, _, body, calls = self.request(
            "/admin/stations", cookie="astribot_session=fixture-operator"
        )
        self.assertEqual(status, 200)
        self.assertIn(b'content="/"', body)
        self.assertIn(b'src="/assets/operator.js"', body)
        self.assertEqual(calls[0][2], "/admin/stations")

    def test_native_login_needs_a_session_and_vendor_listener_is_unchanged(self):
        for path in ("/api/v1/auth/login", "/rlark/api/v1/auth/login"):
            status, _, _, _, calls = self.request(path, method="POST")
            self.assertEqual(status, 401)
            self.assertEqual([call[1:3] for call in calls], [("/internal/authorize", "/api/v1/auth/login")])

        status, location, _, _, _ = self.request(
            "/10.254.1.8", port=self.vendor_port, cookie="astribot_session=fixture-admin"
        )
        self.assertEqual((status, location), (302, "/10.254.1.8/"))
        status, _, _, _, _ = self.request(
            "/rlark/", port=self.vendor_port, cookie="astribot_session=fixture-admin"
        )
        self.assertEqual(status, 404)

    def test_a_vendor_page_reaches_its_robot_without_the_session(self):
        for method, path, seen, body in (
            ("GET", "/10.254.1.8/app.js?v=1", "/app.js?v=1", b'fetch("status")'),
            ("GET", "/10.254.1.8/sub/ws", "/sub/ws", b'fetch("status")'),
            ("GET", "/10.254.1.8/ws", "/ws", b'fetch("/status")'),
            ("POST", "/10.254.1.8/offer", "/api/v1/vendor-pages/10.254.1.8/offer", b'fetch("/status")'),
        ):
            with self.subTest(path=path):
                self.assertEqual(self.request(path, port=self.vendor_port, method=method)[0], 302)
                self.assertTrue(self.robot_calls.empty())
                status, _, _, answer, _ = self.request(
                    path, port=self.vendor_port, method=method, cookie="astribot_session=fixture-admin"
                )
                self.assertEqual((status, answer), (200, body))
                command, asked, headers = self.robot_calls.get_nowait()
                self.assertEqual((command, asked, headers.get("Cookie")), (method, seen, None))
        for path in ("/10.254.1.8x/", "/10.253.1.8/"):
            status, _, _, _, _ = self.request(path, port=self.vendor_port, cookie="astribot_session=fixture-admin")
            self.assertEqual(status, 404)


if __name__ == "__main__":
    unittest.main()
