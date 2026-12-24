"""What the proxy tests share: stubs and an nginx of the release image, all on loopback."""

from http.server import ThreadingHTTPServer
import os
from pathlib import Path
import socket
import subprocess
import threading
import time
from uuid import uuid4

BINARY = os.environ.get("NGINX_BINARY")
RELEASE = Path(__file__).resolve().parents[1]
CONSOLE_FILES = (
    "rlark-ui.shared.nginx.conf",
    "rlark-ui.nginx.conf",
    "rlark-ui.vendor-pages.nginx.conf",
    "rlark-ui.public-server.nginx.conf",
)


def port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def serve(handler, stack):
    """Serves handler until the stack closes and returns its address."""
    server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
    stack.callback(server.server_close)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    return f"http://127.0.0.1:{server.server_port}"


def nginx_path(directory):
    """Where nginx sees the test's directory: a local binary at its own path, the container at its mount."""
    return str(directory) if BINARY else "/harness"


def console_servers(values, listeners, html):
    """The console's servers, which one nginx runs in its image: with the values of the templates' variables, each port
    of listeners moved to the loopback port given for it, and the built pages in html."""
    servers = "\n".join((RELEASE / name).read_text() for name in CONSOLE_FILES)
    for name, value in values.items():
        servers = servers.replace("${" + name + "}", value)
    for published, loopback in listeners.items():
        servers = servers.replace(f"listen {published};", f"listen 127.0.0.1:{loopback};")
    return servers.replace("/usr/share/nginx/html", html)


def start_nginx(directory, servers, ports, stack):
    """Runs nginx with the servers in its http block until the stack closes, and returns once every port listens."""
    path = nginx_path(directory)
    (directory / "nginx.conf").write_text(
        f"error_log stderr notice; pid {path}/nginx.pid;\n"
        f"events {{}}\nhttp {{ include /etc/nginx/mime.types; access_log off;\n{servers}\n}}\n"
    )
    container = f"rlark-proxy-{uuid4().hex}"
    command = [BINARY] if BINARY else [
        "docker", "run", "--rm", "--pull", "never", "--name", container, "--network", "host",
        "--volume", f"{directory}:{path}", "--entrypoint", "nginx", "nginx:1.29.1",
    ]
    command += ["-c", f"{path}/nginx.conf", "-g", "daemon off;"]
    subprocess.run(command + ["-t"], check=True)
    process = subprocess.Popen(command)
    stack.callback(process.wait, 10)
    if BINARY:
        stack.callback(process.terminate)
    else:
        stack.callback(subprocess.run, ["docker", "stop", "-t", "1", container], stdout=subprocess.DEVNULL, check=True)
    for address_port in ports:
        wait_for_listener(address_port, process)


def wait_for_listener(address_port, process):
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline and process.poll() is None:
        try:
            with socket.create_connection(("127.0.0.1", address_port), timeout=0.2):
                return
        except OSError:
            time.sleep(0.05)
    raise RuntimeError(f"nginx failed to listen on loopback port {address_port}")
