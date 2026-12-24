"""Run the public 443 listener on loopback, without TLS, with stubs for DataTools and the navigation page."""

from contextlib import ExitStack
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler
from pathlib import Path
import gzip
import queue
import re
import tempfile
import unittest

from loopback import nginx_path, port, serve, start_nginx

RELEASE = Path(__file__).resolve().parents[1]
HOST = "36.103.180.169"
CONSOLE = f"https://{HOST}:51821"


def data_tools_stub(calls, stack):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def handle_call(self):
            calls.put((self.path, self.headers))
            self.send_response(200)
            self.send_header("Set-Cookie", "access_token=fixture; Max-Age=60; Path=/; SameSite=lax")
            self.send_header("Content-Length", "0")
            self.end_headers()

        do_GET = do_POST = handle_call

    return serve(Handler, stack)


class PublicListenerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        stack = ExitStack()
        cls.addClassCleanup(stack.close)
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        directory.chmod(0o755)
        cls.calls, cls.navigation = queue.Queue(), queue.Queue()
        cls.port = port()
        config = (RELEASE / "fleet-5090-public.nginx.conf").read_text()
        servers = re.search(r"^http \{\n(.*)^\}", config, re.DOTALL | re.MULTILINE)[1]
        servers = re.sub(r"^ +(ssl_\w+|access_log) .*\n", "", servers, flags=re.MULTILINE)
        servers = servers.replace("listen 10.0.2.57:48443 ssl;", f"listen 127.0.0.1:{cls.port};")
        servers = servers.replace("10.254.240.2:20003", data_tools_stub(cls.calls, stack).removeprefix("http://"))
        servers = servers.replace("10.254.240.2:20000", data_tools_stub(cls.navigation, stack).removeprefix("http://"))
        servers = servers.replace("root /conf;", f"root {nginx_path(directory)};")
        (directory / "lab-layout.html.gz").write_bytes(gzip.compress(b"layout"))
        start_nginx(directory, servers, [cls.port], stack)

    def request(self, method, path, **headers):
        connection = HTTPConnection("127.0.0.1", self.port, timeout=3)
        self.addCleanup(connection.close)
        connection.request(method, path, headers={"Host": HOST, **headers})
        response = connection.getresponse()
        response.read()
        return response

    def assert_private(self, response):
        self.assertEqual(response.getheader("Referrer-Policy"), "no-referrer")
        self.assertEqual(response.getheader("Cache-Control"), "private, no-store")

    def test_data_tools_session_is_sent_for_its_own_path_and_kept_from_scripts(self):
        response = self.request("POST", "/data_tools/api/auth/login", Origin=f"https://{HOST}")
        self.assertEqual(response.status, 200)
        self.assertEqual(
            response.headers.get_all("Set-Cookie"),
            ["access_token=fixture; Max-Age=60; Path=/data_tools/; SameSite=lax; Secure; HttpOnly"],
        )
        self.assertIsNone(self.request("GET", "/data_tools/").getheader("Set-Cookie"))

    def test_every_answer_is_private(self):
        for path in ("/", "/data_tools/", "/data_tools/api/datasets", "/rlark/", "/unknown"):
            with self.subTest(path=path):
                self.assert_private(self.request("GET", path))
        refused = self.request("GET", "/data_tools/api/datasets", Origin="https://foreign.example")
        self.assertEqual(refused.status, 403)
        self.assert_private(refused)

    def test_sign_in_and_navigation_links_lead_to_the_shared_console_and_other_addresses_are_closed(self):
        self.calls.queue.clear()  # other tests ask DataTools too
        for path, target in (("/rlark/login?next=/a", "/rlark/login"), ("/rlark/", "/rlark/"), ("/fleet/", "/fleet/")):
            response = self.request("GET", path)
            self.assertEqual((response.status, response.getheader("Location")), (302, f"{CONSOLE}{target}"))
        for method, path in (
            ("GET", "/fleet/data?task=a"),
            ("POST", "/fleet/data"),
            ("GET", "/fleet/api/jobs"),
            ("GET", "/rlark/admin/jobs"),
            ("GET", "/rlark/admin//jobs"),
            ("POST", "/rlark/admin/stations"),
            ("GET", "/rlark/api/v1/clusters"),
            ("GET", "/rlark/api/v1/rlinf.io/v1alpha1/job-summaries?limit=1"),
            ("GET", "/rlark/%2e%2e/data_tools/admin"),
            ("GET", "/data_tools/admin"),
            ("GET", "/data_tools/%61pi/v1/x"),
            ("GET", "/data_tools/api/auth/users"),
        ):
            with self.subTest(method=method, path=path):
                self.assertEqual(self.request(method, path).status, 404)
        self.assertTrue(self.calls.empty())

    def test_navigation_and_lab_layout_are_read_only_and_learn_no_cookie(self):
        self.navigation.queue.clear()  # another test asks for / too
        for path in ("/", "/assets/a.js", "/api/services"):
            with self.subTest(path=path):
                self.assertEqual(self.request("GET", path, Cookie="access_token=fixture").status, 200)
                seen, headers = self.navigation.get_nowait()
                self.assertEqual((seen, headers.get("Cookie")), (path, None))
                self.assertEqual(self.request("POST", path).status, 405)
        layout = self.request("GET", "/lab-layout.html")
        self.assertEqual(layout.status, 200)
        self.assertIn("frame-ancestors 'none'", layout.getheader("Content-Security-Policy"))
        self.assert_private(layout)
        self.assertIsNone(self.request("GET", "/").getheader("Content-Security-Policy"))
        self.assertEqual(self.request("POST", "/lab-layout.html").status, 405)
        self.assertEqual(self.request("GET", "/lab-layout.html.gz").status, 404)


if __name__ == "__main__":
    unittest.main()
