# Stage 1: build the web interface (on the build machine; the result is the same for every platform)
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
COPY internal/lang /src/internal/lang
RUN npm run build

# Stage 2: build the server on the build machine for the target platform (pure Go, no cgo)
FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY plugins ./plugins
COPY --from=web /src/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} go build -trimpath -ldflags="-s -w" -o /out/lighthouse ./cmd/lighthouse

# Stage 3: runtime
FROM alpine:3.22
# Security updates of the base packages that are newer than the image.
RUN apk upgrade --no-cache \
 && apk add --no-cache ca-certificates tzdata \
 && addgroup -g 10001 lighthouse \
 && adduser -D -H -u 10001 -G lighthouse lighthouse \
 && mkdir -p /data /keys \
 && chown lighthouse:lighthouse /data /keys
COPY --from=build /out/lighthouse /usr/local/bin/lighthouse
LABEL org.opencontainers.image.title="WP Lighthouse" \
      org.opencontainers.image.description="Central management for WordPress sites" \
      org.opencontainers.image.licenses="GPL-3.0-or-later"
USER lighthouse
ENV LIGHTHOUSE_LISTEN=:8080 \
    LIGHTHOUSE_DATA_DIR=/data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["lighthouse", "healthcheck"]
ENTRYPOINT ["lighthouse"]
