FROM golang:1.27-bookworm AS build
WORKDIR /src
RUN apt-get update && apt-get install -y --no-install-recommends python3 ca-certificates && rm -rf /var/lib/apt/lists/*
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN mkdir -p /out/data && touch /out/data/.keep && AGP_GO=/usr/local/go/bin/go AGP_NATIVE_CACHE_DIR=/native-go AGP_NATIVE_OUTPUT=/out/antigravity-protocol AGP_NATIVE_VERSION=${VERSION} AGP_NATIVE_GIT_COMMIT=${COMMIT} AGP_NATIVE_BUILD_DATE=${BUILD_DATE} ./scripts/build-native.sh

FROM gcr.io/distroless/base-debian12:nonroot
COPY --from=build /out/antigravity-protocol /antigravity-protocol
COPY --from=build --chown=65532:65532 /out/data/ /data/
ENV AGP_STATE_DIR=/data
ENV AGP_LISTEN=0.0.0.0:8787
WORKDIR /data
USER nonroot:nonroot
EXPOSE 8787
ENTRYPOINT ["/antigravity-protocol"]
CMD ["serve"]
