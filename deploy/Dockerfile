# syntax=docker/dockerfile:1
#
# Marrow: one image for linux/amd64 and linux/arm64, with ffmpeg and
# cloudflared included.
#
#   docker buildx build -f deploy/Dockerfile --platform linux/amd64,linux/arm64 -t marrow .
#
ARG GO_VERSION=1.27
ARG NODE_VERSION=24
ARG ALPINE_VERSION=3.22
ARG CLOUDFLARED_VERSION=2026.8.2

# ---- the web app: plain files, the same for every architecture
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
RUN npm run build

# ---- the binaries: cross-compiled on the build machine, no emulation
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
# The client ID of Marrow's own Trakt app. Empty is fine: the image then
# has no Trakt (docs/development.md).
ARG TRAKT_CLIENT_ID=
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/
COPY --from=web /src/web/dist web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X github.com/usersaynoso/marrow/internal/config.Version=${VERSION} -X github.com/usersaynoso/marrow/internal/config.TraktClientID=${TRAKT_CLIENT_ID}" -o /out/marrow ./cmd/marrow && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X github.com/usersaynoso/marrow/internal/config.Version=${VERSION} -X github.com/usersaynoso/marrow/internal/config.TraktClientID=${TRAKT_CLIENT_ID}" -o /out/marrowctl ./cmd/marrowctl

# ---- cloudflared, from Cloudflare's own image for the target architecture
FROM cloudflare/cloudflared:${CLOUDFLARED_VERSION} AS cloudflared

# ---- the image that runs
FROM alpine:${ALPINE_VERSION}
ARG VERSION=dev
LABEL org.opencontainers.image.title="Marrow" \
      org.opencontainers.image.description="A media control plane for the homelab" \
      org.opencontainers.image.source="https://github.com/usersaynoso/Marrow" \
      org.opencontainers.image.version="${VERSION}"
RUN apk add --no-cache ffmpeg ca-certificates tzdata && \
    addgroup -g 1000 marrow && adduser -D -H -u 1000 -G marrow marrow && \
    mkdir -p /config /media && chown marrow:marrow /config
COPY --from=build /out/marrow /out/marrowctl /usr/local/bin/
COPY --from=cloudflared /usr/local/bin/cloudflared /usr/local/bin/cloudflared
ENV MARROW_DATA_DIR=/config \
    MARROW_ADDR=:7373
USER marrow
VOLUME /config
EXPOSE 7373
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:7373/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/marrow"]
