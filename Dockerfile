FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN mkdir -p /out/data && touch /out/data/.keep && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildDate=${BUILD_DATE}" -o /out/antigravity-protocol ./cmd/antigravity-protocol

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/antigravity-protocol /antigravity-protocol
COPY --from=build --chown=65532:65532 /out/data/ /data/
ENV AGP_STATE_DIR=/data
ENV AGP_LISTEN=0.0.0.0:8787
WORKDIR /data
USER nonroot:nonroot
EXPOSE 8787
ENTRYPOINT ["/antigravity-protocol"]
CMD ["serve"]
