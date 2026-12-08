# -- Base image arguments --------------------------------------------------
ARG NODE_IMAGE=node:22.20.0-bookworm-slim
ARG BASE_IMAGE=nginx:1.29.1

# -- Build stage: the console is built from the commit, not from a host's node_modules --
FROM ${NODE_IMAGE} AS build
ARG NPM_REGISTRY=https://registry.npmjs.org/
ARG VITE_STATION_WHEP=0
ARG VITE_STATION_WHEP_NODES=
ARG RLARK_WEB_BASE=
ENV VITE_STATION_WHEP=$VITE_STATION_WHEP VITE_STATION_WHEP_NODES=$VITE_STATION_WHEP_NODES
ENV RLARK_WEB_BASE=$RLARK_WEB_BASE
ENV VITE_BASE=$RLARK_WEB_BASE
WORKDIR /src/apps/rlark-ui
COPY apps/rlark-ui/ ./
# A context may carry a host's node_modules or dist (the legacy builder ignores rlark-ui.Dockerfile.dockerignore).
RUN --mount=type=cache,target=/root/.npm rm -rf node_modules dist && npm ci --no-audit --no-fund --registry=${NPM_REGISTRY} && npm run build -- --config src/astribot/station-operator/vite.config.mjs

# -- Runtime stage ---------------------------------------------------------
FROM ${BASE_IMAGE}

# Where /api/ goes. The default is the in-cluster Service rlarkadm creates; a compose
# deployment sets it to the gateway container (astribot/release/control-plane/rlark.compose.yaml).
ENV STATION_OPERATOR_URL=http://127.0.0.1:9
ENV RLARK_GATEWAY_URL=http://rlark-gateway.rlark-system.svc:8090
# The image's entrypoint then gives the configuration the machine's name servers (NGINX_LOCAL_RESOLVERS).
ENV NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1
# Empty keeps the internal console at /. /rlark selects the public template.
ARG RLARK_WEB_BASE=
ENV RLARK_WEB_BASE=$RLARK_WEB_BASE
COPY astribot/release/rlark-ui.nginx.conf /etc/nginx/templates/default.conf.template
COPY astribot/release/rlark-ui.web-base.nginx.conf /etc/nginx/rlark-web-base.conf.template
COPY astribot/release/rlark-ui-entrypoint.sh /rlark-ui-entrypoint.sh
# 门户登录页与其静态资源（发布树里 dist 的资产名带哈希，复制成固定名供 login.html 引用）。
COPY astribot/release/login.html /usr/share/nginx/html/login.html
COPY --from=build /src/apps/rlark-ui/dist/assets/astribot-login-hero-*.jpg /usr/share/nginx/html/login-hero.jpg
COPY --from=build /src/apps/rlark-ui/dist/assets/astribot-logo-light-*.png /usr/share/nginx/html/astribot-logo-light.png
COPY --from=build /src/apps/rlark-ui/dist /usr/share/nginx/html
# nginx answers on port 80 (whoever runs the image maps it). No EXPOSE: BuildKit's built-in Dockerfile frontend writes
# a pointer of its own into an EXPOSE's history entry, and the same console was another image every build.
RUN chmod +x /rlark-ui-entrypoint.sh
ENTRYPOINT ["/rlark-ui-entrypoint.sh"]
CMD ["nginx", "-g", "daemon off;"]
