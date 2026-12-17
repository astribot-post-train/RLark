# The image of the Addon storage-relay (apps/rlark/pkg/addons/catalog/storage-relay): Samba, sharing a node's
# directory. Ubuntu is the office registry's mirror/ by digest (astribot/release/mirror; elsewhere
# docker.io/library/ubuntu by the same digest: --build-arg), apt reaches Ubuntu's archive at repo.huaweicloud.com
# over HTTP (the base has no CA bundle; apt checks the archive's signatures).
ARG BASE=registry.rlark.internal:5443/mirror/ubuntu@sha256:45e9ddc6895604674618a409ca9f73d301da8fdb75fe330e8e9a27b3b219e4ad
FROM ${BASE}
RUN sed -i -e 's#http://archive.ubuntu.com/ubuntu/#http://repo.huaweicloud.com/ubuntu/#' -e 's#http://security.ubuntu.com/ubuntu/#http://repo.huaweicloud.com/ubuntu/#' /etc/apt/sources.list \
    && apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends samba \
    && rm -rf /var/lib/apt/lists/* /etc/samba/smb.conf
ENTRYPOINT []
