FROM ghcr.io/cybozu/golang:1.26.11.1_noble@sha256:548f10d90cc3389e7f6d22253fa02ae867b89e684c8f6b54e970f29316fc20c1 AS builder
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
