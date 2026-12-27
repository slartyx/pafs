# syntax=docker/dockerfile:1.7
# plain.audio.fs – one static binary (pafs) with the web UI embedded, plus a static ffmpeg for transcoding.

# 1) frontend (React/Vite) -> backend/internal/web/dist
FROM node:24-alpine AS web
WORKDIR /src/frontend
COPY VERSION /src/VERSION
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

# 2) backend (Go, static binary with the frontend embedded; version from VERSION)
FROM golang:1.27-alpine AS build
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY VERSION /src/VERSION
COPY backend/ ./
COPY --from=web /src/backend/internal/web/dist ./internal/web/dist
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X plainaudiofs/internal/version.Number=$(cat /src/VERSION)" \
      -o /out/pafs ./cmd/pafs \
 && mkdir -p /out/cache

# 3) a static ffmpeg (libopus, libmp3lame) for transcoding: ~80 MB, no shared libraries needed
FROM mwader/static-ffmpeg:9.0.1 AS ffmpeg

# 4) runtime: distroless, no shell, runs as non-root (uid 65532)
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/pafs /pafs
COPY --from=ffmpeg /ffmpeg /usr/local/bin/ffmpeg
# scaled covers; a volume mounted here keeps them across container updates
COPY --from=build --chown=65532:65532 /out/cache /cache
ENV PAFS_LISTEN_ADDR=:8080 \
    PAFS_MUSIC_DIR=/music \
    PAFS_CACHE_DIR=/cache \
    PAFS_FFMPEG=/usr/local/bin/ffmpeg
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 CMD ["/pafs", "healthcheck"]
ENTRYPOINT ["/pafs"]
CMD ["serve"]
