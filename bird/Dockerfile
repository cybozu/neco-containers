# BIRD container

# Stage1: build from source
FROM ghcr.io/cybozu/ubuntu-dev:26.04.20261127@sha256:55b0d410c97c18f98d7ec664543069c3b21ca8dd0aee73000269f021dcb3cc57 AS build
ENV BIRD_HASH=7f56164eead51c2d16aea85cef784376e13fb58afd167587027e91e401b38209

ARG BIRD_VERSION=3.4.1
WORKDIR /work

RUN apt-get update \
    && apt-get -y install --no-install-recommends \
       iproute2 \
       flex \
       bison \
       libncurses5-dev \
       libssh-dev \
    && rm -rf /var/lib/apt/lists/*

RUN curl -fsSL https://bird.nic.cz/download/bird-${BIRD_VERSION}.tar.gz -o bird-${BIRD_VERSION}.tar.gz \
    && echo "${BIRD_HASH} bird-${BIRD_VERSION}.tar.gz" | sha256sum -c - \
    && tar xzf bird-${BIRD_VERSION}.tar.gz

WORKDIR /work/bird-${BIRD_VERSION}

RUN ./configure \
      --prefix=/usr/local/bird \
      --sysconfdir=/etc/bird \
      --with-runtimedir=/run/bird \
      --with-protocols=bgp,rpki,bfd,pipe,static \
    && make \
    && make install

COPY bird-copyright /usr/local/bird/copyright


# Stage2: setup runtime container
FROM ghcr.io/cybozu/ubuntu:26.04.20261127@sha256:2077f34fd5e84785193eb489c5ff304d66e8a69eca2680a610fc840321eda1ff
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

RUN apt-get update \
    && apt-get -y install --no-install-recommends \
       libssh-4 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=build /usr/local/bird /usr/local/bird/
COPY --from=build /etc/bird /etc/bird/
# iproute2 >= 6.x (Ubuntu 26.04) installs its config files under /usr/share/iproute2
COPY --from=build /usr/share/iproute2 /etc/iproute2/

ENV PATH=/usr/local/bird/sbin:"$PATH"

ENTRYPOINT ["/usr/local/bird/sbin/bird", "-f"]
