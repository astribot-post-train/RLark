# -- Base image arguments --------------------------------------------------
ARG NODE_IMAGE=node:22.20.0-bookworm-slim
ARG BASE_IMAGE=nginx:1.29.1

# -- Build stage: the console is built from the commit, not from a host's node_modules --
FROM ${NODE_IMAGE} AS build
ARG NPM_REGISTRY=https://registry.npmjs.org/
ARG VITE_STATION_WHEP=0
ARG VITE_STATION_WHEP_NODES=
ENV VITE_STATION_WHEP=$VITE_STATION_WHEP VITE_STATION_WHEP_NODES=$VITE_STATION_WHEP_NODES
WORKDIR /src/apps/rlark-ui
COPY apps/rlark-ui/ ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund --registry=${NPM_REGISTRY} \
    && npm run build -- --config src/astribot/station-operator/vite.config.mjs \
    && node scripts/verify-build-assets.mjs dist \
    && node src/astribot/sign-in/build.mjs dist

# -- Runtime stage ---------------------------------------------------------
FROM ${BASE_IMAGE}

# The addresses behind the console are the compose file's (RLARK_GATEWAY_URL, ASTRIBOT_IAM_URL, STATION_OPERATOR_URL:
# astribot/release/control-plane/rlark.compose.yaml). With this the image's entrypoint adds the machine's name servers
# (NGINX_LOCAL_RESOLVERS).
ENV NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1
# One nginx runs the three servers and the maps they share.
COPY astribot/release/rlark-ui.shared.nginx.conf /etc/nginx/templates/rlark-shared.conf.template
COPY astribot/release/rlark-ui.nginx.conf /etc/nginx/templates/default.conf.template
COPY astribot/release/rlark-ui.vendor-pages.nginx.conf /etc/nginx/templates/rlark-vendor-pages.conf.template
COPY astribot/release/rlark-ui.public-server.nginx.conf /etc/nginx/templates/99-rlark-public-server.conf.template
COPY astribot/release/snippets/ /etc/nginx/snippets/
COPY astribot/release/no-public-page.html /usr/share/nginx/html/
# The sign-in page's pictures, copied out of dist to the names without a hash that login.html refers to.
COPY --from=build /src/apps/rlark-ui/dist/assets/astribot-login-hero-*.jpg /usr/share/nginx/html/login-hero.jpg
COPY --from=build /src/apps/rlark-ui/dist/assets/astribot-logo-light-*.png /usr/share/nginx/html/astribot-logo-light.png
COPY --from=build /src/apps/rlark-ui/dist /usr/share/nginx/html
# nginx answers on port 80 (whoever runs the image maps it). No EXPOSE: BuildKit's built-in Dockerfile frontend writes
# a pointer of its own into an EXPOSE's history entry, and the same console was another image every build.
