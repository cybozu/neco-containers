# Grafana container

# Stage1: build from source
FROM ghcr.io/cybozu/golang:1.27-noble AS build
ARG GRAFANA_VERSION=13.3.1

ENV NODE_OPTIONS=--max_old_space_size=8000

WORKDIR /work/grafana
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN curl -sSLf https://github.com/grafana/grafana/archive/v${GRAFANA_VERSION}.tar.gz | \
    tar zxf - --strip-components 1 -C /work/grafana
COPY *.patch /work/
RUN patch -p1 < /work/viewers_can_explore.patch
RUN patch -p1 < /work/disable-unversioned-plugin-install.patch

# install unzip (required for download-catalog-plugins.sh)
RUN apt update && apt install -y --no-install-recommends unzip && rm -rf /var/lib/apt/lists/*
COPY catalog-plugins-defaults /work/grafana/scripts/catalog-plugins-defaults
RUN mkdir -p data/plugins-bundled
RUN scripts/download-catalog-plugins.sh --os $(go env GOOS) --arch $(go env GOARCH)

ENV NPM_CONFIG_REGISTRY=https://npm.flatt.tech/
# Install Node.js 24.x & yarn
# https://nodesource.com/products/distributions
RUN --mount=type=secret,id=npmrc,target=/root/.npmrc \
    curl -fsSL https://deb.nodesource.com/setup_24.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/* \
    && npm install --global yarn@1.22.22
    # `node` container image, which is used to build this product in the upsteram, includes yarn 1.22.22 at this time.

ENV YARN_NPM_REGISTRY_SERVER="https://npm.flatt.tech/"
RUN --mount=type=secret,id=npmrc,target=/run/secrets/npmrc \
    if [ -f /run/secrets/npmrc ]; then \
      TOKEN=$(sed -n 's|^.*:_authToken=||p' /run/secrets/npmrc | tr -d "\"'" | head -n 1) && \
      export YARN_NPM_REGISTRIES="{\"https://npm.flatt.tech/\":{\"npmAlwaysAuth\":true,\"npmAuthToken\":\"${TOKEN}\"}}"; \
    fi && \
    yarn install --immutable
ENV NODE_ENV=production
RUN yarn build

ENV GOPROXY=https://golang.flatt.tech
RUN --mount=type=secret,id=netrc,target=/root/.netrc \
    go mod download
RUN make build-go

# Stage2: setup runtime container
# refer to : https://github.com/grafana/grafana/blob/v10.1.5/Dockerfile#L76-L165
FROM ghcr.io/cybozu/ubuntu:24.04
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

ARG GF_UID="10000"
ARG GF_GID="10000"

ENV PATH=/usr/share/grafana/bin:$PATH \
    GF_PATHS_CONFIG="/etc/grafana/grafana.ini" \
    GF_PATHS_DATA="/var/lib/grafana" \
    GF_PATHS_HOME="/usr/share/grafana" \
    GF_PATHS_LOGS="/var/log/grafana" \
    GF_PATHS_PLUGINS="/var/lib/grafana/plugins" \
    GF_PATHS_PROVISIONING="/etc/grafana/provisioning"

WORKDIR $GF_PATHS_HOME

COPY --from=build /work/grafana/conf ./conf

RUN mkdir -p "$GF_PATHS_HOME/.aws" && \
    groupadd -r -g $GF_GID grafana && \
    useradd -r -u $GF_UID -g grafana grafana && \
    mkdir -p "$GF_PATHS_PROVISIONING/datasources" \
             "$GF_PATHS_PROVISIONING/dashboards" \
             "$GF_PATHS_PROVISIONING/notifiers" \
             "$GF_PATHS_PROVISIONING/plugins" \
             "$GF_PATHS_PROVISIONING/access-control" \
             "$GF_PATHS_PROVISIONING/alerting" \
             "$GF_PATHS_LOGS" \
             "$GF_PATHS_PLUGINS" \
             "$GF_PATHS_HOME/data/plugins-bundled" \
             "$GF_PATHS_DATA" && \
    cp "conf/sample.ini" "$GF_PATHS_CONFIG" && \
    cp "conf/ldap.toml" /etc/grafana/ldap.toml && \
    chown -R 10000:10000 "$GF_PATHS_DATA" "$GF_PATHS_HOME/.aws" "$GF_PATHS_LOGS" "$GF_PATHS_PLUGINS" "$GF_PATHS_PROVISIONING" && \
    chmod -R 777 "$GF_PATHS_DATA" "$GF_PATHS_HOME/.aws" "$GF_PATHS_LOGS" "$GF_PATHS_PLUGINS" "$GF_PATHS_PROVISIONING"

COPY --from=build /work/grafana/bin/grafana* /work/grafana/bin/*/grafana* ./bin/
COPY --from=build /work/grafana/public ./public
COPY --from=build /work/grafana/LICENSE ./LICENSE
COPY --from=build /work/grafana/conf/defaults.ini ./conf/defaults.ini
COPY --from=build /work/grafana/data/plugins-bundled /usr/share/grafana/data/plugins-bundled

EXPOSE 3000

COPY --from=build /work/grafana/packaging/docker/run.sh /run.sh

USER 10000:10000
ENTRYPOINT [ "/run.sh" ]
