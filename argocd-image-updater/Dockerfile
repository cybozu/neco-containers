# syntax=docker/dockerfile:1

ARG ARGOCD_IMAGE_UPDATER_VERSION=1.4.1
# Argocd image updater requires the git commit hash in Makefile.
# https://github.com/argoproj-labs/argocd-image-updater/blob/1b622412d7ecc2392e86bd5d1d2fee755fc71ca1/Makefile#L18
ARG ARGOCD_IMAGE_UPDATER_GIT_COMMIT=a8f67384e7cf12c77f421468ca108e461ef84c2b
ARG AWSCLI_VERSION=2.42.7

FROM scratch AS argocd-image-updater-src
ARG ARGOCD_IMAGE_UPDATER_VERSION
ADD --checksum=sha256:a4db7e357ebff132f752fd1dc3f5f89970621f4d2f88eb98ebde300619255a09 \
    https://github.com/argoproj-labs/argocd-image-updater/archive/refs/tags/v${ARGOCD_IMAGE_UPDATER_VERSION}.tar.gz /src.tar.gz

FROM scratch AS awscli-download-amd64
ARG AWSCLI_VERSION
ADD --checksum=sha256:cee18910517b04198a454cc23c52c17181974f90f22a04b02b7d01d7935227ec \
    https://awscli.amazonaws.com/awscli-exe-linux-x86_64-${AWSCLI_VERSION}.zip /awscliv2.zip
ADD --checksum=sha256:8db49b564be2a0f410db05aa5a003a425c4282a1d5e687ab19346f96f6114dbe \
    https://awscli.amazonaws.com/awscli-exe-linux-x86_64-${AWSCLI_VERSION}.zip.sig /awscliv2.sig

FROM scratch AS awscli-download-arm64
ARG AWSCLI_VERSION
ADD --checksum=sha256:6258377c4517a9c8faee3df3402f3b7573288576be32676cebf84faa6720dc73 \
    https://awscli.amazonaws.com/awscli-exe-linux-aarch64-${AWSCLI_VERSION}.zip /awscliv2.zip
ADD --checksum=sha256:8533e66da7cf9812c1a609ff5c48e8de4a1f6952c3a4a3c205587aa4472b5ea7 \
    https://awscli.amazonaws.com/awscli-exe-linux-aarch64-${AWSCLI_VERSION}.zip.sig /awscliv2.sig

FROM awscli-download-${TARGETARCH} AS awscli-download

FROM ghcr.io/cybozu/golang:1.26.11.2_noble@sha256:a9dc8ceeff5b294415cb15f7e6ae4afbc48a8e4a8c6862b88afc87f2edd9f3ed AS builder
ENV GOPROXY=https://golang.flatt.tech

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG ARGOCD_IMAGE_UPDATER_GIT_COMMIT

WORKDIR /work/argocd-image-updater

RUN --mount=type=bind,from=argocd-image-updater-src,source=/src.tar.gz,target=/tmp/src.tar.gz \
    tar xzf /tmp/src.tar.gz --strip-components=1 -C .

RUN --mount=type=secret,id=netrc,target=/root/.netrc \
    mkdir -p dist && \
    OS=${TARGETOS} ARCH=${TARGETARCH} make build GIT_COMMIT=${ARGOCD_IMAGE_UPDATER_GIT_COMMIT}

FROM ghcr.io/cybozu/ubuntu:24.04.20261127@sha256:c9cca10617a71eadf2a1018f735bb0117a1e3defe26db2f74e01fcbb92bf05f1
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

RUN groupadd -g 10000 argocd && \
    useradd -r -u 10000 -g argocd argocd && \
    mkdir -p /home/argocd && \
    chown argocd:argocd /home/argocd

RUN apt-get update && \
    apt-get install -y --no-install-recommends \
        git \
        gpg \
        gpg-agent \
        openssh-client \
        tini \
        unzip && \
    rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# awscli
WORKDIR /work
COPY awscli-gpg-public-key.pub .
RUN --mount=type=bind,from=awscli-download,source=/awscliv2.zip,target=/work/awscliv2.zip \
    --mount=type=bind,from=awscli-download,source=/awscliv2.sig,target=/work/awscliv2.sig \
    # Verify
    gpg --import awscli-gpg-public-key.pub && \
    gpg --verify awscliv2.sig awscliv2.zip && \
    ## Install
    unzip awscliv2.zip && \
    ./aws/install && \
    rm -rf ./aws

COPY --from=builder /work/argocd-image-updater/dist/argocd-image-updater /manager
COPY --from=builder /work/argocd-image-updater/hack/git-ask-pass.sh /usr/local/bin/git-ask-pass.sh
COPY --from=builder /work/argocd-image-updater/LICENSE /usr/local/argocd-image-updater/LICENSE

USER 10000:10000

ENTRYPOINT ["/usr/bin/tini", "--", "/manager"]
