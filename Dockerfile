# syntax=docker/dockerfile:1
FROM golang:1.27-bookworm AS build
WORKDIR /src
ENV GOAMD64=v1
RUN apt-get update && apt-get install -y --no-install-recommends python3 ca-certificates && rm -rf /var/lib/apt/lists/*
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN mkdir -p /out/data && touch /out/data/.keep && AGP_GO=/usr/local/go/bin/go AGP_NATIVE_CACHE_DIR=/native-go AGP_NATIVE_OUTPUT=/out/antigravity-protocol AGP_NATIVE_VERSION=${VERSION} AGP_NATIVE_GIT_COMMIT=${COMMIT} AGP_NATIVE_BUILD_DATE=${BUILD_DATE} ./scripts/build-native.sh

FROM gcr.io/distroless/base-debian13:nonroot
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
LABEL org.opencontainers.image.title="Antigravity Protocol" \
      org.opencontainers.image.source="https://github.com/killerprojecte/antigravity-protocol" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.created="${BUILD_DATE}"
COPY --from=build --chmod=0555 /out/antigravity-protocol /antigravity-protocol
COPY --from=build --chown=65532:65532 /out/data/ /data/
ENV AGP_STATE_DIR=/data
ENV AGP_LISTEN=0.0.0.0:8787
WORKDIR /data
USER nonroot:nonroot
EXPOSE 8787
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/antigravity-protocol", "healthcheck"]
ENTRYPOINT ["/antigravity-protocol"]
CMD ["serve"]
