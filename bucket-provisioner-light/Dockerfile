FROM ghcr.io/cybozu/golang:1.26.12.1_noble@sha256:519503a7ead6dcd42967f7afb5c0dfada638ee55c479635588d31c62f054bd2f AS builder
ENV GOPROXY=https://golang.flatt.tech

WORKDIR /workspace

COPY go.mod go.sum ./
RUN --mount=type=secret,id=netrc,target=/root/.netrc \
    go mod download

COPY . .

RUN CGO_ENABLED=0 go build -ldflags="-s -w" -trimpath -o /out/bucket-provisioner-light ./main.go

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/cybozu/neco-containers"

COPY --from=builder /out/bucket-provisioner-light /bucket-provisioner-light
USER 10000:10000

ENTRYPOINT ["/bucket-provisioner-light"]
