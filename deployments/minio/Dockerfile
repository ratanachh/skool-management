# Stage 1: Build minio and mc from source
FROM golang:1.24-alpine AS build

ARG RELEASE=RELEASE.2025-04-22T22-12-26Z
ARG MC_RELEASE=RELEASE.2025-04-16T18-13-26Z
ENV CGO_ENABLED=0

RUN apk add -U --no-cache git ca-certificates

# Build MinIO Server from GitHub release
RUN git clone --depth 1 --branch ${RELEASE} https://github.com/minio/minio.git /minio-src && \
    cd /minio-src && \
    GOOS=linux go build -trimpath -ldflags "-X github.com/minio/minio/cmd.Version=${RELEASE}" -o /go/bin/minio .

# Build MinIO Client (mc) from GitHub release
RUN go install github.com/minio/mc@${MC_RELEASE}

# Stage 2: Runtime image
FROM alpine:3.20

ARG RELEASE=RELEASE.2025-04-22T22-12-26Z

LABEL maintainer="MinIO Community" \
      version="${RELEASE}"

RUN apk add -U --no-cache ca-certificates curl bash && \
    chmod -R 777 /usr/bin

COPY --from=build /go/bin/minio /usr/bin/minio
COPY --from=build /go/bin/mc /usr/bin/mc

EXPOSE 9000 9001
VOLUME ["/data"]

ENTRYPOINT ["/usr/bin/minio"]
CMD ["server", "/data", "--console-address", ":9001"]
