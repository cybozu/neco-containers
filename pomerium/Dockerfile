# syntax=docker/dockerfile:1

# Follow upstream's major/minor version, but refer latest patch version.
# https://github.com/pomerium/pomerium/blob/85e8e7b85806924d41343fd5703ac9c491f95965/.tool-versions
# It temporarily differs from the upstream version to address a security release. https://nodejs.org/en/blog/vulnerability/december-2026-security-releases
ARG NODE_VERSION=24.24.0 

FROM scratch AS source
ARG POMERIUM_VERSION=0.34.2
ARG POMERIUM_CHECKSUM=2caaad01731db0cc2469306ced1467dd7fd5b75c7bac77cebc1623d4bf27c80b
ADD --checksum=sha256:${POMERIUM_CHECKSUM} \
    https://github.com/pomerium/pomerium/archive/v${POMERIUM_VERSION}.tar.gz /pomerium.tar.gz

FROM scratch AS node-amd64
ARG NODE_VERSION
ADD --checksum=sha256:dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937 \
    https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-x64.tar.gz /node.tar.gz

FROM scratch AS node-arm64
ARG NODE_VERSION
ADD --checksum=sha256:b6f6681e3560e4d61ffbcd6686e25640624276f4b6b28015647bbeee0fb9a5a8 \
    https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-arm64.tar.gz /node.tar.gz

# Select the right download stage based on the target architecture
FROM node-${TARGETARCH} AS node-download

FROM ghcr.io/cybozu/golang:1.27.4.2_noble@sha256:d67fe74db8e836f3da613a05a680a473a09ff035a977e4afd5280508310a8d72 AS build
ENV GOPROXY=https://golang.flatt.tech
# Fetch npm packages via Takumi Guard. The environment variable takes precedence over
# any .npmrc (including one passed as the npmrc secret), so the registry is always the proxy.
ENV NPM_CONFIG_REGISTRY=https://npm.flatt.tech/

RUN --mount=type=bind,from=node-download,source=/node.tar.gz,target=/tmp/node.tar.gz \
    mkdir -p /opt/node \
 && tar xf /tmp/node.tar.gz -C /opt/node --strip-components=1
ENV PATH="/opt/node/bin:${PATH}"

WORKDIR /work/pomerium
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
COPY --from=source /pomerium.tar.gz /tmp/pomerium.tar.gz
RUN tar zxf /tmp/pomerium.tar.gz --strip-components 1 && rm /tmp/pomerium.tar.gz

# Env var so that the npm ci inside `make build-ui` skips scripts too.
ENV NPM_CONFIG_IGNORE_SCRIPTS=true
RUN --mount=type=secret,id=npmrc,target=/root/.npmrc \
    cd ui; npm ci
# `make build-ui` runs `npm ci` again, so it needs the credentials too.
RUN --mount=type=secret,id=npmrc,target=/root/.npmrc \
    make build-ui

RUN --mount=type=secret,id=netrc,target=/root/.netrc \
    go mod download
RUN make build-go NAME=pomerium
RUN touch /config.yaml

# ref: https://github.com/pomerium/pomerium/blob/85e8e7b85806924d41343fd5703ac9c491f95965/.github/Dockerfile-release
FROM gcr.io/distroless/base-nossl-debian13:latest@sha256:ca1c7e6a875e59345ae6ff182a1e0930f0ca1ffef23a9b830f8823ab348ad5dd
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

# Note: `ENV AUTOCERT_DIR=/data/autocert` from upstream is omitted because Neco manages
#       TLS certificates via cert-manager rather than using Pomerium's autocert.

WORKDIR /pomerium
COPY --from=build /work/pomerium/bin/* /bin/
COPY --from=build /config.yaml ./config.yaml
COPY --from=build /work/pomerium/LICENSE ./LICENSE
ENTRYPOINT [ "/bin/pomerium" ]
CMD ["-config","/pomerium/config.yaml"]
