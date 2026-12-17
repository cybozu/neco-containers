# syntax=docker/dockerfile:1
ARG MEOWS_RUNNER_TAG=2.339.1-ubuntu24.04-meows0.31.10
ARG MEOWS_RUNNER_CHECKSUM=sha256:79ff55786b6944fd70026fc66c092001c7d5ef8a42e548df3641635e6830e55c
ARG AWSCLI_VERSION=2.43.2

FROM scratch AS awscli-download-amd64
ARG AWSCLI_VERSION
ADD --checksum=sha256:2202f3325020120d15bb607616addab35844abc415ed948a325aa8d6b634b705 \
    https://awscli.amazonaws.com/awscli-exe-linux-x86_64-${AWSCLI_VERSION}.zip /awscliv2.zip

FROM scratch AS awscli-download-arm64
ARG AWSCLI_VERSION
ADD --checksum=sha256:52e04e8ca1543c04096cbea59e5cad719b7f3fbefe78745ada59eab35cee1a04 \
    https://awscli.amazonaws.com/awscli-exe-linux-aarch64-${AWSCLI_VERSION}.zip /awscliv2.zip

FROM awscli-download-${TARGETARCH} AS awscli-download

FROM ghcr.io/cybozu/golang:1.26.12.1_noble@sha256:519503a7ead6dcd42967f7afb5c0dfada638ee55c479635588d31c62f054bd2f AS builder
ENV GOPROXY=https://golang.flatt.tech

WORKDIR /go/src/github.com/fullstorydev/grpcurl
ARG GRPCURL_VERSION=1.9.4
ARG GRPCURL_SHA256=bea899ba2f483a951bf40aa05d41e069dd2f7bfe52d2a229717abfdb5620cb7c
ADD --checksum=sha256:${GRPCURL_SHA256} \
    "https://github.com/fullstorydev/grpcurl/archive/v${GRPCURL_VERSION}.tar.gz" \
    grpcurl.tar.gz
RUN --mount=type=secret,id=netrc,target=/root/.netrc \
    tar -x -z --strip-components 1 -f grpcurl.tar.gz \
    && GOARCH=${TARGETARCH} CGO_ENABLED=0 go build -ldflags "-X \"main.version=${GRPCURL_VERSION}\"" -o /go/bin/grpcurl ./cmd/grpcurl

FROM ghcr.io/cybozu-go/meows-runner:${MEOWS_RUNNER_TAG}@${MEOWS_RUNNER_CHECKSUM}
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

USER root

# Disable gh telemetry: https://cli.github.com/telemetry
ENV GH_TELEMETRY=false
ENV DO_NOT_TRACK=true

RUN curl -sSLf https://cli.github.com/packages/githubcli-archive-keyring.gpg -o /etc/apt/keyrings/githubcli-archive-keyring.gpg \
    && chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/github-cli.list

RUN COMMON_PACKAGES=" \
        apache2-utils \
        bash-completion \
        bind9-dnsutils \
        binutils \
        bsdmainutils \
        conntrack \
        expect \
        file \
        gdb \
        iperf3 \
        iproute2 \
        iputils-ping \
        jq \
        less \
        lsb-release \
        lv \
        moreutils \
        mysql-client \
        net-tools \
        openssh-client \
        perl-modules \
        python3-requests \
        rclone \
        rsync \
        s3cmd \
        smartmontools \
        socat \
        sqlite3 \
        strace \
        sysstat \
        tcpdump \
        telnet \
        traceroute \
        unzip \
        vim \
    " \
    CUSTOM_PACKAGES=" \
        build-essential \
        gh \
        git \
    " \
    && apt-get update && apt-get install -y --no-install-recommends $COMMON_PACKAGES $CUSTOM_PACKAGES \
    && rm -rf /var/lib/apt/lists/* \
    && setcap -r /usr/bin/ping

WORKDIR /work
RUN --mount=type=bind,from=awscli-download,source=/awscliv2.zip,target=/work/awscliv2.zip \
    unzip awscliv2.zip && \
    ./aws/install && \
    rm -rf ./aws

COPY install-necocli /usr/local/bin
COPY --from=builder /go/bin/grpcurl /usr/local/bin
COPY --from=builder /go/src/github.com/fullstorydev/grpcurl/LICENSE /usr/local/grpcurl/LICENSE

USER 10000
