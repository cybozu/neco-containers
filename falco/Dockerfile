FROM ghcr.io/cybozu/ubuntu-dev:24.04.20261104@sha256:f7e031a6c04507d34e085b97dd7b1dc485996a5e53348d1f5dc73ce6bc159817 AS builder

ARG FALCO_VERSION=0.45.1
ARG FALCO_COMMIT=2869c4b133333006059fae181ecfee7772ab0463 # 0.45.1
ARG BPFTOOL_COMMIT=134c34d987b1a301ffbbc22a51b31502befbeafe # v7.3.0

# reference: https://github.com/falcosecurity/falco/blob/master/.github/workflows/reusable_build_packages.yaml
RUN apt-get update && apt-get install -y --no-install-recommends \
    autoconf \
    automake \
    clang \
    cmake \
    libelf-dev \
    libtool \
    linux-headers-generic \
    llvm \
    m4 \
    pkg-config \
    zlib1g-dev \
    && rm -rf /var/lib/apt/lists/*

RUN git clone https://github.com/libbpf/bpftool.git /tmp/bpftool && \
    git -C /tmp/bpftool checkout -q ${BPFTOOL_COMMIT}

WORKDIR /tmp/bpftool
RUN git submodule update --init && \
    make -C src install && \
    rm -rf /tmp/bpftool

WORKDIR /work
RUN curl -fsSL -o /tmp/falco-${FALCO_COMMIT}.tar.gz https://github.com/falcosecurity/falco/archive/${FALCO_COMMIT}.tar.gz && \
    tar -xzf /tmp/falco-${FALCO_COMMIT}.tar.gz --strip-components=1 && \
    rm /tmp/falco-${FALCO_COMMIT}.tar.gz

RUN cmake -B skeleton-build -S . \
    -DUSE_BUNDLED_DEPS=ON \
    -DCREATE_TEST_TARGETS=Off \
    -DFALCO_VERSION=${FALCO_VERSION} \
    && cmake --build skeleton-build --target ProbeSkeleton -j"$(nproc)"

RUN cmake -B build -S . \
    -DCMAKE_BUILD_TYPE=Release \
    -DCPACK_GENERATOR=TGZ \
    -DUSE_BUNDLED_DEPS=On \
    -DFALCO_ETC_DIR=/etc/falco \
    -DMODERN_BPF_SKEL_DIR=/work/skeleton-build/skel_dir \
    -DBUILD_DRIVER=Off \
    -DUSE_JEMALLOC=On \
    -DUSE_MIMALLOC=Off \
    -DFALCO_VERSION=${FALCO_VERSION} \
    && cmake --build build --target falco -j"$(nproc)"

# CPack strips the binary (CPACK_STRIP_FILES=ON) even though it is compiled with -ggdb.
# Replace it with the unstripped one so that symbols and debug info can be resolved.
RUN ARCH=$(uname -m) && \
    cmake --build build --target package && \
    tar -xf "build/falco-${FALCO_VERSION}-${ARCH}.tar.gz" -C /tmp && \
    mv "/tmp/falco-${FALCO_VERSION}-${ARCH}" /install && \
    install -m 0755 build/userspace/falco/falco /install/usr/bin/falco && \
    rm -rf /install/usr/src/falco-* \
           /install/usr/bin/falcoctl \
           /install/etc/falcoctl

# Fetch debug symbols of libc and libstdc++ so that profilers such as perf can resolve their function names.
# The packages must exactly match the versions installed in the runtime image (the build IDs must match),
# so this stage uses the same base image as the runtime stage and downloads them from Launchpad,
# which keeps old versions unlike the Ubuntu archive.
FROM ghcr.io/cybozu/ubuntu:24.04.20261104@sha256:d352ea0ca39845d0c724bcb974826bb530ea3879e7d1637e8b3d27797adcfa0d AS dbgsym

RUN ARCH=$(dpkg --print-architecture) && \
    LIBC_VERSION=$(dpkg-query -W -f='${Version}' libc6) && \
    LIBSTDCXX_VERSION=$(dpkg-query -W -f='${Version}' libstdc++6) && \
    mkdir -p /tmp/dbgsym /dbgsym && \
    curl -fsSL -o /tmp/dbgsym/libc6-dbg.deb \
        "https://launchpad.net/ubuntu/+archive/primary/+files/libc6-dbg_${LIBC_VERSION}_${ARCH}.deb" && \
    curl -fsSL -o /tmp/dbgsym/libstdc++6-dbgsym.ddeb \
        "https://launchpad.net/ubuntu/+archive/primary/+files/libstdc++6-dbgsym_${LIBSTDCXX_VERSION}_${ARCH}.ddeb" && \
    dpkg-deb -x /tmp/dbgsym/libc6-dbg.deb /dbgsym && \
    dpkg-deb -x /tmp/dbgsym/libstdc++6-dbgsym.ddeb /dbgsym && \
    rm -rf /tmp/dbgsym

FROM ghcr.io/cybozu/ubuntu:24.04.20261104@sha256:d352ea0ca39845d0c724bcb974826bb530ea3879e7d1637e8b3d27797adcfa0d
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

COPY --from=builder /install/ /
COPY --from=dbgsym /dbgsym/usr/lib/debug/ /usr/lib/debug/
# Change the falco config within the container to enable ISO 8601 output.
COPY falco.iso8601_timeformat.yaml /etc/falco/config.d/

CMD ["/usr/bin/falco"]
