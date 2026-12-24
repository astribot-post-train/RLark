#!/bin/bash
# The images of the isolated run, from this tree with the local Go toolchain
# for the programs: station-controller, station-agent and
# station-wireguard, station-v2/rlark (RLark's own programs and station-api in
# one image, as astribot/release/rlark.Dockerfile lays them out) and the console.
#   build-local.sh TAG
set -euo pipefail
TAG=$1
REPO=$(cd "$(dirname "$0")/../../../.." && pwd)
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
image() { # name entrypoint user directory package
  mkdir -p "$W/$1$(dirname "$2")" "$W/$1/tmp" && chmod 1777 "$W/$1/tmp"
  (cd "$REPO/$4" && GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$W/$1$2" "$5")
  printf 'FROM scratch\nCOPY . /\nUSER %s\nENTRYPOINT ["%s"]\n' "$3" "$2" > "$W/$1.Dockerfile"
  docker build -q -f "$W/$1.Dockerfile" -t "station-v2/$1:$TAG" "$W/$1" >/dev/null
}
mkdir -p "$W/station-controller/usr/share/rlark" && cp -r "$REPO/apps/rlark/pkg/addons/catalog" "$W/station-controller/usr/share/rlark/addons"
image station-controller /station-controller 65532 astribot/station ./cmd/station-controller
image station-agent /usr/local/bin/station-agent 65532 apps/rlark ./astribot/cmd/station-agent
image station-wireguard /station-gateway 0 astribot/station-gateway .
# RLark: server, station-api, controller-manager, gateway, the agents and their tools.
mkdir -p "$W/rlark/usr/local/bin" "$W/rlark/tmp" && chmod 1777 "$W/rlark/tmp"
for program in $(cd "$REPO/apps/rlark" && ls -d cmd/* astribot/cmd/* | grep -v crd-api-docgen); do
  (cd "$REPO/apps/rlark" && GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$W/rlark/usr/local/bin/${program##*/}" "./$program")
done
printf 'FROM alpine:3.20\nCOPY . /\n' > "$W/rlark.Dockerfile"
docker build -q -f "$W/rlark.Dockerfile" -t "station-v2/rlark:$TAG" "$W/rlark" >/dev/null
# The console, built with the local npm and served as astribot/release/rlark-ui.Dockerfile serves it; nginx is the one base image.
(cd "$REPO/apps/rlark-ui" && npm ci --no-audit --no-fund >/dev/null && npm run build >/dev/null)
mkdir -p "$W/rlark-ui" && cp -r "$REPO/apps/rlark-ui/dist" "$REPO/astribot/release/snippets" "$W/rlark-ui/" && cp "$REPO"/astribot/release/rlark-ui.{shared,vendor-pages}.nginx.conf "$REPO/astribot/release/rlark-ui.nginx.conf" "$W/rlark-ui/"
cat > "$W/rlark-ui.Dockerfile" <<'DOCKERFILE'
FROM nginx:1.29.1
ENV RLARK_GATEWAY_URL=http://rlark-gateway.rlark-system.svc:8090
ENV NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1
COPY rlark-ui.shared.nginx.conf /etc/nginx/templates/rlark-shared.conf.template
COPY rlark-ui.nginx.conf /etc/nginx/templates/default.conf.template
COPY rlark-ui.vendor-pages.nginx.conf /etc/nginx/templates/rlark-vendor-pages.conf.template
COPY snippets /etc/nginx/snippets
COPY dist /usr/share/nginx/html
DOCKERFILE
docker build -q -f "$W/rlark-ui.Dockerfile" -t "station-v2/rlark-ui:$TAG" "$W/rlark-ui" >/dev/null
docker images --format '{{.Repository}}:{{.Tag}} {{.Size}}' | grep "^station-v2/.*:$TAG"
