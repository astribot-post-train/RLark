"""Run the console's internal and public servers on loopback with a local nginx binary or its release image."""

from contextlib import ExitStack
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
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
PAGE = "/rlark/admin/stations/network"
API = "/rlark/api/v1"
STATION = f"{API}/station"
GROUP = f"{API}/rlinf.io/v1alpha1"
NODE = f"{GROUP}/nodes/station-1"
SCAN = f"{STATION}/site-network/sites/site-a/scan"
RESTART = f"{NODE}/machine-restart?namespace=agent"
GET_ROUTES = [
    f"{NODE}/hardware-summary?namespace=agent",
    f"{NODE}/hardware-history?namespace=agent&metric=cpu&hours=24",
    f"{API}/clusters",
    f"{API}/site-nodes?cluster_id=site-a",
    f"{STATION}/machines",
    f"{STATION}/site-network",
    f"{STATION}/site-network/spec",
    SCAN,
    f"{NODE}?namespace=agent",
    f"{GROUP}/job-summaries",
    f"{GROUP}/job-summaries?limit=20&tagSelector=team=a",
    f"{GROUP}/jobs/tags",
]
WRITE_ROUTES = [
    ("PUT", f"{STATION}/site-network/sites/site-a/discovery"),
    ("POST", SCAN),
    ("PUT", f"{GROUP}/robots/power"),
    ("POST", f"{GROUP}/robots/pose"),
    ("PUT", f"{NODE}/robot-pose?namespace=agent"),
    ("PUT", f"{NODE}/robot-call?namespace=agent"),
    ("PUT", f"{NODE}/robot-call-mute?namespace=agent"),
    ("PUT", f"{NODE}/robot-holder?namespace=agent"),
    ("POST", RESTART),
]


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
            calls.put((role, self.command, self.path, headers, body))
            status = 200
            response = {}
            if role == "iam":
                token = headers.get("Authorization", "").removeprefix("Bearer ")
                token = token or headers.get("Cookie", "").removeprefix("astribot_session=")
                if token == "unavailable":
                    status = 503
                elif token == "missing-token":
                    pass
                elif token not in {"admin", "guest", "operator", "viewer", "unadmitted-guest"}:
                    status = 401
                elif self.path.startswith("/internal/admin/") and token != "admin":
                    status = 403
                elif (
                    self.path == "/internal/admit"
                    and token == "guest"
                    and headers.get("X-Original-URI") == "/admin/iam"
                ):
                    status = 403
                elif self.path == "/internal/admit" and token in {"operator", "viewer"}:
                    status = 403
                elif self.path == "/internal/admit" and token == "unadmitted-guest":
                    status, response = 403, {"X-IAM-Page-Redirect": "/login"}
                else:
                    response = {"X-IAM-Upstream": f"gateway-{token}", "X-IAM-User": token}
                    if token == "guest":
                        response["X-IAM-Route"] = "station-operator"
            if role == "gateway" and headers.get("Authorization") != "Bearer gateway-admin":
                status = 403
            if role == "gateway" and "deny=1" in self.path:
                status = 403
            self.send_response(status)
            for name, value in response.items():
                self.send_header(name, value)
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(json.dumps({"upstream": role}).encode())

        do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = handle_call

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    stack.callback(server.server_close)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    return f"http://127.0.0.1:{server.server_port}"


class PublicProxyTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        stack = ExitStack()
        cls.addClassCleanup(stack.close)
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        # nginx workers need to traverse the temporary directory to serve HTML.
        directory.chmod(0o755)
        cls.calls = queue.Queue()
        values = {
            "ASTRIBOT_IAM_URL": stub("iam", cls.calls, stack),
            "RLARK_GATEWAY_URL": stub("gateway", cls.calls, stack),
            "STATION_OPERATOR_URL": stub("guest", cls.calls, stack),
            "NGINX_LOCAL_RESOLVERS": "127.0.0.1",
        }
        cls.inner_port, cls.public_port = port(), port()
        binary = os.environ.get("NGINX_BINARY")
        prefix = str(directory) if binary else "/harness"
        command = [binary] if binary else [
            "docker", "run", "--rm", "--pull", "never", "--network", "host",
            "--volume", f"{directory}:{prefix}",
            "--entrypoint", "nginx",
            "nginx:1.29.1",
        ]
        assets = directory / "assets"
        assets.mkdir()
        (assets / "console.js").write_text("console bundle")
        (assets / "console.css").write_text("console styles")
        (assets / "operator.js").write_text("operator bundle")
        (assets / "operator.css").write_text("operator styles")
        (directory / "index.html").write_text(
            '<meta name="rlark-web-base" content="/">'
            '<script src="/assets/console.js"></script>'
            '<link rel="stylesheet" href="/assets/console.css">'
        )
        entry = directory / "src/astribot/station-operator"
        entry.mkdir(parents=True)
        (entry / "index.html").write_text(
            '<meta name="rlark-web-base" content="/">'
            '<script src="/assets/operator.js"></script>'
            '<link rel="stylesheet" href="/assets/operator.css">'
        )
        shutil.copytree(RELEASE / "snippets", directory / "snippets")
        internal = (RELEASE / "rlark-ui.nginx.conf").read_text()
        public_server = (RELEASE / "rlark-ui.public-server.nginx.conf").read_text()
        for name, value in values.items():
            internal = internal.replace("${" + name + "}", value)
            public_server = public_server.replace("${" + name + "}", value)
        internal = internal.replace("listen 80;", f"listen 127.0.0.1:{cls.inner_port};")
        public_server = public_server.replace("listen 18081;", f"listen 127.0.0.1:{cls.public_port};")
        internal = internal.replace("/usr/share/nginx/html", prefix)
        public_server = public_server.replace("/usr/share/nginx/html", prefix)
        (directory / "index.html").write_text(
            '<meta name="rlark-web-base" content="/rlark">'
            '<meta name="rlark-edition" content="full">'
            '<script src="/assets/console.js"></script>'
            '<link rel="stylesheet" href="/assets/console.css">'
        )
        (directory / "login.html").write_text('login')
        # Both listeners run in one Nginx process, as in the image.
        (directory / "nginx.conf").write_text(
            f"error_log stderr; pid {prefix}/nginx.pid;\n"
            f"events {{}}\nhttp {{ include /etc/nginx/mime.types; access_log off;\n{internal}\n{public_server}\n}}"
        )
        args = ["-c", f"{prefix}/nginx.conf", "-g", "daemon off;"]
        subprocess.run(command + args + ["-t"], check=True)
        # Use an explicit name so cleanup stops the Docker server process.
        if binary:
            proc = subprocess.Popen(command + args)
            stack.callback(proc.wait, 10)
            stack.callback(proc.terminate)
        else:
            container = f"rlark-proxy-{uuid4().hex}"
            proc = subprocess.Popen(command[:3] + ["--name", container] + command[3:] + args)
            stack.callback(proc.wait, 10)
            stack.callback(subprocess.run, ["docker", "stop", "-t", "1", container],
                           stdout=subprocess.DEVNULL, check=True)
        cls.wait_for_listener(cls.public_port, proc)

    @staticmethod
    def wait_for_listener(address_port, proc):
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline and proc.poll() is None:
            try:
                with socket.create_connection(("127.0.0.1", address_port), timeout=0.2):
                    return
            except OSError:
                time.sleep(0.05)
        raise RuntimeError(f"nginx failed to listen on loopback port {address_port}")

    def request(self, method, path, *, internal=False, **headers):
        conn = HTTPConnection("127.0.0.1", self.inner_port if internal else self.public_port, timeout=3)
        self.addCleanup(conn.close)
        request_headers = {"Host": f"localhost:{self.public_port}", **headers}
        body = b'{"test":true}' if method in {"POST", "PUT", "PATCH"} else None
        if body:
            request_headers["Content-Type"] = "application/json"
        conn.request(method, path, body, request_headers)
        response = conn.getresponse()
        result = response.status, response.read()
        self.last_headers = {key: value for key, value in response.getheaders()}
        conn.close()
        calls = []
        while not self.calls.empty():
            calls.append(self.calls.get_nowait())
        return *result, calls

    def credentials(self, role="admin"):
        return {
            "Authorization": f"Bearer {role}",
            "Origin": f"https://localhost:{self.public_port}",
            "Sec-Fetch-Site": "same-origin",
        }

    def test_internal_and_public_listeners_keep_their_paths_and_auth(self):
        status, _, calls = self.request("GET", "/", internal=True, Cookie="astribot_session=admin", **{"X-Real-IP": "1.2.3.4"})
        self.assertEqual(status, 200)
        self.assertEqual(calls[0][3]["X-Real-IP"], "127.0.0.1")
        self.assertEqual(calls[0][3]["X-Original-URI"], "/")
        status, _, calls = self.request("GET", "/rlark/")
        self.assertEqual(status, 302)
        self.assertEqual(self.last_headers.get("Location"), "/rlark/login?next=/rlark/")
        status, _, _ = self.request("GET", "/rlark/", Cookie="astribot_session=admin")
        self.assertEqual(status, 404)
        status, _, _ = self.request("GET", "/rlark/login")
        self.assertEqual(status, 200)
        public_config = (RELEASE / "rlark-ui.public-server.nginx.conf").read_text()
        self.assertIn("Path=/rlark/;", public_config)
        self.assertIn("proxy_cookie_path / /rlark/;", public_config)
        self.assertNotIn('Path=/; Max-Age=', public_config)
        self.assertEqual(self.request("GET", "/", Cookie="astribot_session=admin")[0], 404)

    def test_administrator_page(self):
        status, body, calls = self.request("GET", PAGE, Cookie="astribot_session=admin")
        self.assertEqual(status, 200)
        self.assertIn(b'content="/rlark"', body)
        self.assertEqual([(r, m, p) for r, m, p, _, _ in calls], [
            ("iam", "GET", "/internal/admin/admit"),
        ])
        self.assertEqual(calls[0][3]["X-Original-URI"], "/admin/stations/network")
        self.assertEqual(self.request("GET", PAGE)[0], 302)
        self.assertEqual(self.request("POST", PAGE, **self.credentials())[0], 403)

    def test_a_refused_account_ends_at_a_page_and_not_in_a_redirect_loop(self):
        for path in ("/rlark/", "/rlark/admin/stations"):
            for role in ("operator", "viewer"):
                with self.subTest(path=path, role=role):
                    status, body, _ = self.request("GET", path, Cookie=f"astribot_session={role}")
                    self.assertEqual(status, 403)
                    self.assertIn(b"no access to the public console", body)
            status, _, _ = self.request("GET", path, Cookie="astribot_session=unadmitted-guest")
            self.assertEqual((status, self.last_headers.get("Location")), (302, "/rlark/login"))

    def test_only_the_public_listener_marks_the_public_edition(self):
        for path in ("/rlark/admin/stations", "/rlark/admin/jobs"):
            for internal, edition in ((True, b"full"), (False, b"public")):
                with self.subTest(path=path, internal=internal):
                    _, body, _ = self.request("GET", path, internal=internal, Cookie="astribot_session=admin")
                    self.assertIn(b'name="rlark-edition" content="' + edition + b'"', body)

    def test_exact_public_admin_aliases_redirect_to_stations(self):
        for path in ("/rlark/admin", "/rlark/admin/"):
            for method in ("GET", "HEAD"):
                with self.subTest(path=path, method=method):
                    status, _, calls = self.request(method, path)
                    self.assertEqual(status, 302)
                    self.assertEqual(self.last_headers.get("Location"), "/rlark/admin/stations")
                    self.assertEqual(calls, [])
            for method in ("POST", "PUT", "PATCH", "DELETE"):
                with self.subTest(path=path, method=method):
                    status, _, calls = self.request(method, path, **self.credentials())
                    self.assertEqual(status, 405)
                    self.assertEqual(calls, [])

    def test_exact_routes_and_gateway_auth(self):
        for method, path in [("GET", p) for p in GET_ROUTES] + WRITE_ROUTES:
            with self.subTest(method=method, path=path):
                credentials = self.credentials() if method != "GET" else {"Cookie": "astribot_session=admin"}
                status, _, calls = self.request(method, path, **credentials, **{
                    "X-IAM-User": "spoof", "X-RLark-Submitter": "spoof",
                    "X-Original-URI": "/ignored", "X-Original-Method": "PATCH",
                    "X-Real-IP": "1.2.3.4",
                })
                self.assertEqual(status, 200)
                iam, gateway = calls
                canonical = path.removeprefix("/rlark")
                self.assertEqual(iam[:3], ("iam", "GET", "/internal/admin/authorize"))
                self.assertEqual(iam[3]["X-Original-Method"], method)
                self.assertEqual(iam[3]["X-Original-URI"], canonical)
                self.assertEqual(iam[3]["X-Real-IP"], "127.0.0.1")
                self.assertEqual(iam[4], b"")
                self.assertEqual(gateway[:3], ("gateway", method, canonical))
                self.assertEqual(gateway[3]["Authorization"], "Bearer gateway-admin")
                self.assertEqual(gateway[3]["X-IAM-User"], "admin")
                self.assertNotIn("X-RLark-Submitter", gateway[3])
                self.assertNotIn("Cookie", gateway[3])
                self.assertEqual(gateway[4], b"" if method == "GET" else b'{"test":true}')
        self.assertEqual(self.request("GET", f"{API}/clusters?deny=1", **self.credentials())[0], 403)

    def test_role_denial_and_iam_failure(self):
        for role in ("guest", "operator", "viewer"):
            for method, path in [("GET", PAGE), ("GET", "/rlark/admin/jobs"), ("GET", "/rlark/admin/iam"), ("GET", GET_ROUTES[0]), ("POST", RESTART)]:
                with self.subTest(role=role, path=path):
                    status, _, calls = self.request(method, path, **self.credentials(role))
                    self.assertEqual(status, 403)
                    self.assertEqual([call[0] for call in calls], ["iam"])
        for role, expected in [("anonymous", 401), ("unavailable", 500), ("missing-token", 500)]:
            status, _, calls = self.request("GET", GET_ROUTES[0], **self.credentials(role))
            self.assertEqual(status, expected)
            self.assertEqual([call[0] for call in calls], ["iam"])
        self.assertEqual(self.request("GET", GET_ROUTES[0], **self.credentials())[0], 200)

    def test_writes_require_bearer_and_same_origin(self):
        cases = [
            (401, {"Cookie": "astribot_session=admin", "Authorization": ""}),
            (401, {"Authorization": "Basic admin"}),
            (403, {"Origin": ""}),
            (403, {"Origin": "null"}),
            (403, {"Origin": "https://foreign.example"}),
            (403, {"Origin": "http://localhost"}),
            (403, {"Origin": "https://localhost"}),
            (403, {"Sec-Fetch-Site": "same-site"}),
        ]
        for expected, overrides in cases:
            with self.subTest(overrides=overrides):
                status, _, calls = self.request("POST", RESTART, **(self.credentials() | overrides))
                self.assertEqual(status, expected)
                self.assertEqual(calls, [])

    def test_denies_other_methods_paths_and_noncanonical_uris(self):
        denied = [
            ("PATCH", NODE), ("GET", RESTART), ("DELETE", RESTART),
            ("POST", GET_ROUTES[0]), ("POST", f"{STATION}/machines/admit"),
            ("GET", f"{API}/auth/login"), ("GET", f"{API}/jobs"),
            ("GET", f"{GROUP}/jobs"), ("GET", f"{GROUP}/jobs?limit=20"),
            ("HEAD", f"{GROUP}/jobs"), ("HEAD", f"{GROUP}/jobs/tags"),
            ("HEAD", f"{GROUP}/job-summaries"),
            ("POST", f"{GROUP}/jobs"), ("PUT", f"{GROUP}/jobs"),
            ("PATCH", f"{GROUP}/jobs"), ("DELETE", f"{GROUP}/jobs"),
            ("POST", f"{GROUP}/job-summaries"), ("PUT", f"{GROUP}/job-summaries"),
            ("PATCH", f"{GROUP}/job-summaries"), ("DELETE", f"{GROUP}/job-summaries"),
            ("GET", f"{GROUP}/job-summaries/"), ("GET", f"{GROUP}/job-summaries/extra"),
            ("GET", f"{GROUP}/jobs/public-summary"),
            ("POST", f"{GROUP}/jobs/tags"), ("PATCH", f"{GROUP}/jobs/job-1"),
            ("GET", f"{GROUP}/jobs/job-1"), ("GET", f"{GROUP}/jobs/job-1/logs"),
            ("GET", f"{GROUP}/nodes"), ("PUT", f"{STATION}/site-network/spec"),
            ("GET", "/rlark/admin/jobs/"), ("GET", "/rlark/admin/jobs/job-1"),
            ("GET", "/rlark/admin/iam/extra"), ("GET", "/rlark/api/iam/users/u_1"),
            ("GET", "/rlark/admin/network"), ("GET", f"{PAGE}/"),
            ("GET", "/_iam_admin_page"), ("GET", "/_iam_admin_api"),
            ("GET", "/rlark/internal/admin/authorize"),
            ("GET", PAGE.replace("/network", "/%6eetwork")),
            ("POST", RESTART.replace("/station-1/", "//station-1/")),
            ("POST", RESTART.replace("/station-1/", "/station-1%2f")),
            ("POST", RESTART.replace("/station-1/", "/./station-1/")),
            ("POST", RESTART.replace("/station-1/", "/x/../station-1/")),
            ("POST", RESTART.replace("/station-1/", "/station-1%252f")),
        ]
        for method, path in denied:
            with self.subTest(method=method, path=path):
                status, _, calls = self.request(method, path, **self.credentials())
                self.assertEqual(status, 404)
                self.assertEqual(calls, [])

    def test_jobs_and_iam_documents_use_admin_admit_and_login_redirect(self):
        pages = (("/rlark/admin/jobs", "/admin/jobs"), ("/rlark/admin/iam", "/admin/iam"))
        for path, original in pages:
            for method in ("GET", "HEAD"):
                with self.subTest(path=path, method=method):
                    status, body, calls = self.request(method, path, Cookie="astribot_session=admin")
                    self.assertEqual(status, 200)
                    if method == "GET":
                        self.assertIn(b'content="/rlark"', body)
                    self.assertEqual(calls[0][:3], ("iam", "GET", "/internal/admin/admit"))
                    self.assertEqual(calls[0][3]["X-Original-URI"], original)
                    self.assertEqual(calls[0][3]["X-Original-Method"], method)
                    self.assertEqual([call[0] for call in calls], ["iam"])
            status, _, calls = self.request("GET", path)
            self.assertEqual(status, 302)
            self.assertEqual(self.last_headers.get("Location"), f"/rlark/login?next={path}")
            self.assertEqual([call[0] for call in calls], ["iam"])
            for method in ("POST", "PUT", "PATCH", "DELETE"):
                status, _, calls = self.request(method, path, **self.credentials())
                self.assertEqual(status, 403)
                self.assertEqual(calls, [])

    def test_iam_admin_reads_reach_iam_and_not_the_gateway(self):
        reads = (
            "/rlark/api/iam/me",
            "/rlark/api/iam/sessions",
            "/rlark/api/iam/users",
            "/rlark/api/iam/audit",
        )
        for path in reads:
            with self.subTest(path=path):
                status, _, calls = self.request(
                    "GET", path,
                    Cookie="astribot_session=admin",
                    Authorization="Bearer admin",
                    **{"X-IAM-User": "spoof", "X-Original-URI": "/ignored"},
                )
                self.assertEqual(status, 200)
                admit, upstream = calls
                self.assertEqual(admit[:3], ("iam", "GET", "/internal/admin/admit"))
                self.assertEqual(admit[3]["X-Original-URI"], path.removeprefix("/rlark"))
                self.assertEqual(upstream[:3], ("iam", "GET", path.removeprefix("/rlark")))
                self.assertIn("astribot_session=admin", upstream[3].get("Cookie", ""))
                self.assertEqual(upstream[3].get("Authorization"), "Bearer admin")
                self.assertNotIn("X-IAM-User", upstream[3])
                self.assertNotEqual(upstream[3].get("Authorization"), "Bearer gateway-admin")
                for role in ("guest", "operator", "viewer"):
                    status, _, calls = self.request("GET", path, **self.credentials(role))
                    self.assertEqual(status, 403)
                    self.assertEqual([call[2] for call in calls], ["/internal/admin/admit"])
                status, _, calls = self.request("GET", path)
                self.assertEqual(status, 401)
                self.assertEqual([call[2] for call in calls], ["/internal/admin/admit"])
                for method in ("POST", "PUT", "PATCH", "DELETE", "HEAD"):
                    status, _, calls = self.request(method, path, **self.credentials())
                    if method == "HEAD":
                        self.assertEqual(status, 200)
                        self.assertEqual(calls[1][2], path.removeprefix("/rlark"))
                    else:
                        self.assertEqual(status, 403)
                        self.assertEqual(calls, [])

    def test_session_station_and_camera_paths_stay(self):
        status, _, calls = self.request("GET", "/rlark/api/iam/session", Cookie="astribot_session=operator")
        self.assertEqual(status, 200)
        self.assertEqual(calls[0][:3], ("iam", "GET", "/api/iam/session"))
        self.assertEqual(len(calls), 1)
        self.assertNotIn("/internal/admin/", calls[0][2])

    def test_guest_reads_keep_legacy_iam_and_service(self):
        credentials = self.credentials("guest")
        path = "/rlark/admin/stations"
        status, body, calls = self.request("GET", path, **credentials)
        self.assertEqual(status, 200)
        self.assertIn(b"operator.js", body)
        self.assertEqual(calls[0][2], "/internal/admit")
        for path in [
            f"{STATION}/stations?limit=20",
            f"{STATION}/stations/station-1/body-state",
            f"{STATION}/stations/station-1/operations/receipt-1",
            f"{NODE}/cameras/head.jpg",
        ]:
            with self.subTest(path=path):
                status, _, calls = self.request("GET", path, **credentials)
                self.assertEqual(status, 200)
                iam, guest = calls
                self.assertEqual(iam[2], "/internal/authorize")
                self.assertEqual(guest[:3], ("guest", "GET", path.removeprefix("/rlark")))
                self.assertEqual(guest[3]["Authorization"], "Bearer gateway-guest")

    def test_station_page_assets_load_for_guest_and_administrator_on_each_listener(self):
        for internal in (True, False):
            with self.subTest(internal=internal):
                for role, script, stylesheet in (
                    ("guest", "operator.js", "operator.css"),
                    ("admin", "console.js", "console.css"),
                ):
                    credentials = self.credentials(role)
                    status, body, _ = self.request(
                        "GET", "/rlark/admin/stations", internal=internal, **credentials
                    )
                    self.assertEqual(status, 200)
                    self.assertIn(f'/rlark/assets/{script}'.encode(), body)
                    self.assertIn(f'/rlark/assets/{stylesheet}'.encode(), body)

                    for asset, content_type in (
                        (script, "application/javascript"),
                        (stylesheet, "text/css"),
                    ):
                        status, body, _ = self.request(
                            "GET", f"/rlark/assets/{asset}", internal=internal, **credentials
                        )
                        self.assertEqual(status, 200)
                        self.assertEqual(self.last_headers.get("Content-Type"), content_type)
                        self.assertIn(b"bundle" if asset.endswith(".js") else b"styles", body)

                status, _, _ = self.request(
                    "GET", "/rlark/assets/operator.js", internal=internal
                )
                self.assertEqual(status, 302)
                self.assertEqual(
                    self.last_headers.get("Location"),
                    "/rlark/login?next=/rlark/assets/operator.js",
                )

                status, _, _ = self.request("GET", "/rlark/admin/stations", internal=internal)
                self.assertEqual(status, 302)
                self.assertEqual(
                    self.last_headers.get("Location"),
                    "/rlark/login?next=/rlark/admin/stations",
                )

                guest = self.credentials("guest")
                status, _, _ = self.request(
                    "GET", "/rlark/admin/iam", internal=internal, **guest
                )
                self.assertIn(status, (302, 403))
                if status == 302:
                    self.assertEqual(self.last_headers.get("Location"), "/rlark/")
                if not internal:
                    status, _, _ = self.request("GET", PAGE, internal=internal, **guest)
                    self.assertEqual(status, 403)


if __name__ == "__main__":
    unittest.main(verbosity=2)
