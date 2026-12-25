# Envoy container

# Stage1: build from source
FROM ghcr.io/cybozu/golang:1.27.4.2_resolute@sha256:0ddbebb97d9fefa0961dd10fdccedc40a4b805d28f21f21d92faa2f7b071d2f1 AS build

COPY . /work

WORKDIR /work

RUN CGO_ENABLED=0 go install -ldflags="-w -s" ./pkg/probe

# Stage2: setup runtime container
# Upstream uses the `nonroot` tag (UID 65532) for its distroless image.
# https://github.com/envoyproxy/envoy/blob/b2d89e0ae53916f28770771fbdd49c5c99c5c5a2/distribution/docker/Dockerfile-envoy#L61
# We use the `latest` tag instead and run Envoy as the non-privileged `nobody` user
# (UID 65534) via `USER nobody` below, keeping the same UID as the previous image.
FROM gcr.io/distroless/base-nossl-debian13:latest@sha256:aab9cf53da97798026be648b5437aedac7ea65ef03cdc43b2a5f362e07f4f603
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

COPY workspace/envoy /usr/local/bin/envoy
COPY workspace/LICENSE /usr/local/share/doc/envoy/LICENSE
COPY envoy.yaml /etc/envoy/envoy.yaml
COPY --from=build /go/bin/probe /usr/local/bin/probe

EXPOSE 9901

USER nobody
ENTRYPOINT ["/usr/local/bin/envoy"]
CMD ["-c", "/etc/envoy/envoy.yaml"]
