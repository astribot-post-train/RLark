# The image of the Addon storage-relay (apps/rlark/pkg/addons/catalog/storage-relay): Samba, sharing a node's
# directory. apt reaches Ubuntu's archive at repo.huaweicloud.com over HTTP (the base has no CA bundle; apt checks the
# archive's signatures).
ARG BASE=ubuntu:22.04
FROM ${BASE}
RUN sed -i -e 's#http://archive.ubuntu.com/ubuntu/#http://repo.huaweicloud.com/ubuntu/#' -e 's#http://security.ubuntu.com/ubuntu/#http://repo.huaweicloud.com/ubuntu/#' /etc/apt/sources.list \
    && apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends samba \
    && rm -rf /var/lib/apt/lists/* /etc/samba/smb.conf
ENTRYPOINT []
