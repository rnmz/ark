# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS=linux
ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o /out/shard . \
    && mkdir -p /out/storage /out/logs

FROM gcr.io/distroless/static-debian12:nonroot AS runtime

WORKDIR /app

COPY --from=build --chown=65532:65532 /out/shard /app/shard
COPY --from=build --chown=65532:65532 /out/storage /app/storage
COPY --from=build --chown=65532:65532 /out/logs /app/logs

USER 65532:65532

EXPOSE 9090

ENTRYPOINT ["/app/shard"]
CMD ["-config", "/app/config.json"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD ["/app/shard", "-healthcheck", "-config", "/app/config.json"]
