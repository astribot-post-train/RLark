"""Apply the retired-entry routes to the managed 443 configuration."""
import re
import sys
from pathlib import Path

baseline = Path(sys.argv[1]).read_text()
redirects = Path(__file__).with_name("rlark-fleet-retired-entry.nginx.conf").read_text()
start = baseline.index("    location = /s/")
end = baseline.index("    location = /data_tools ", start)
data_tools_end = baseline.index("    location / {", end)
server_end = baseline.index("\n  }", data_tools_end)
data_tools = baseline[end:data_tools_end]
data_tools = data_tools.replace("      proxy_cookie_path / /data_tools/;\n", "")
data_tools = re.sub(
    r"(    location (?:\^~ /data_tools/(?:api/)?|= /data_tools) \{\n)",
    r"\1      proxy_hide_header Set-Cookie;\n",
    data_tools,
)
data_tools = data_tools.replace(
    "    location ^~ /data_tools/api/ {\n      proxy_hide_header Set-Cookie;",
    "    location ^~ /data_tools/api/ {\n      proxy_hide_header Set-Cookie;\n"
    "      add_header Set-Cookie $data_tools_response_cookie always;",
)
cookie_map = """  map $upstream_http_set_cookie $data_tools_response_cookie {
    default "";
    "~*^(access_token=[^;]*);(.*?)Path=/(;.*)?$" "$1;$2Path=/data_tools/$3";
  }
"""
server_start = baseline.index("  server {")
start_guard = ("    if ($rlark_bad_uri = 1) { return 404; }\n"
               "    if ($fleet_bad_uri = 1) { return 404; }\n")
print(baseline[:server_start] + cookie_map + baseline[server_start:start] + start_guard
      + "".join("    " + line + "\n" if line else "\n" for line in redirects.splitlines())
      + data_tools + baseline[server_end:], end="")
