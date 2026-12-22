# -- Base image arguments --------------------------------------------------
ARG GO_BASE_IMAGE=golang:1.26-alpine
ARG RUNTIME_BASE_IMAGE=ubuntu:22.04

# -- Build stage -----------------------------------------------------------
FROM ${GO_BASE_IMAGE} AS iam-builder
# Where Go modules come from: the build site names its proxy (goproxy.cn); empty is Go's own default.
ARG GOPROXY
ENV CGO_ENABLED=0 GOOS=linux GOMODCACHE=/go/pkg/mod GOCACHE=/root/.cache/go-build

WORKDIR /src
COPY api/go.mod api/go.sum ./api/
COPY sdks/execution-go/go.mod sdks/execution-go/go.sum ./sdks/execution-go/
COPY apps/rlark/go.mod apps/rlark/go.sum ./apps/rlark/
COPY astribot/station/go.mod astribot/station/go.sum ./astribot/station/
COPY astribot/station/network/tunneldoc/go.mod ./astribot/station/network/tunneldoc/
RUN --mount=type=cache,target=/go/pkg/mod go mod download -C apps/rlark

COPY api/ ./api/
COPY sdks/execution-go/ ./sdks/execution-go/
COPY apps/rlark/ ./apps/rlark/
COPY astribot/station/ ./astribot/station/

WORKDIR /src/apps/rlark
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go test ./astribot/authorization && \
    go build -o /out/ ./astribot/cmd/astribot-iam

# One program at a time: linking them together needs more memory than the management machine gives a build.
FROM iam-builder AS builder
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    for program in \
        cmd/server cmd/controller-manager cmd/gateway cmd/agent cmd/network-sidecar \
        cmd/rlarkadm cmd/rlarkctl cmd/rlark-tools \
        astribot/cmd/csi-nodepath astribot/cmd/station-api astribot/cmd/station-operator; \
    do go build -o /out/ ./$program || exit 1; done

# -- IAM alone (--target iam) ----------------------------------------------
# The image to roll astribot-iam by itself: one binary and the CA certificates.
FROM ${RUNTIME_BASE_IMAGE} AS iam
COPY --from=iam-builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=iam-builder /out/astribot-iam /usr/local/bin/astribot-iam

# -- Runtime stage ---------------------------------------------------------
FROM ${RUNTIME_BASE_IMAGE}

# The CA certificates the programs trust: the Go image's bundle (Mozilla's, as Ubuntu's ca-certificates is), so the
# image is built without a package index.
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

# One layer a program: a node pulls only the programs that changed.
COPY --from=builder /out/server             /usr/local/bin/server
COPY --from=builder /out/controller-manager /usr/local/bin/controller-manager
COPY --from=builder /out/gateway            /usr/local/bin/gateway
COPY --from=builder /out/agent              /usr/local/bin/agent
COPY --from=builder /out/network-sidecar    /usr/local/bin/network-sidecar
COPY --from=builder /out/rlarkadm           /usr/local/bin/rlarkadm
COPY --from=builder /out/rlarkctl           /usr/local/bin/rlarkctl
COPY --from=builder /out/rlark-tools        /usr/local/bin/rlark-tools
COPY --from=builder /out/csi-nodepath       /usr/local/bin/csi-nodepath
COPY --from=builder /out/station-api        /usr/local/bin/station-api
COPY --from=builder /out/astribot-iam       /usr/local/bin/astribot-iam
COPY --from=builder /out/station-operator   /usr/local/bin/station-operator
