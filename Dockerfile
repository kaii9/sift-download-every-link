# syntax=docker/dockerfile:1.7

# Stage 1: Build shared React/TypeScript Web/PWA UI natively on build platform
FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web-builder
WORKDIR /src/desktop
COPY desktop/package.json desktop/package-lock.json ./
RUN npm ci
COPY desktop/ ./
RUN npm run build

# Stage 2: Cross-compile unified pure-Go 1.25 sift-engine
FROM --platform=$BUILDPLATFORM golang:1.25-bookworm AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src/pan
COPY pan/go.mod pan/go.sum ./
RUN go mod download
COPY pan/ ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -tags nowebtorrent,purego_utp -trimpath -ldflags "-s -w" \
    -o /out/sift-engine ./cmd/sift-engine

# Stage 3: Fetch static Linux media/cloud companion binaries for target arch
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS tools-fetcher
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tar xz-utils unzip \
    && rm -rf /var/lib/apt/lists/*
RUN set -eux; \
    mkdir -p /tools/yt-dlp /tools/ffmpeg /tools/bin; \
    case "${TARGETARCH}" in \
      amd64) \
        YTDLP_ASSET="yt-dlp_linux"; \
        FF_ASSET="ffmpeg-master-latest-linux64-gpl.tar.xz"; \
        QJS_ASSET="qjs-linux-x86_64"; \
        RCLONE_ARCH="amd64" ;; \
      arm64) \
        YTDLP_ASSET="yt-dlp_linux_aarch64"; \
        FF_ASSET="ffmpeg-master-latest-linuxarm64-gpl.tar.xz"; \
        QJS_ASSET="qjs-linux-aarch64"; \
        RCLONE_ARCH="arm64" ;; \
      *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --retry 3 "https://github.com/yt-dlp/yt-dlp/releases/latest/download/${YTDLP_ASSET}" \
      -o /tools/yt-dlp/yt-dlp; \
    chmod +x /tools/yt-dlp/yt-dlp; \
    curl -fsSL --retry 3 "https://github.com/yt-dlp/FFmpeg-Builds/releases/download/latest/${FF_ASSET}" \
      -o /tmp/ffmpeg.tar.xz; \
    mkdir -p /tmp/ff && tar -xJf /tmp/ffmpeg.tar.xz -C /tmp/ff; \
    cp "$(find /tmp/ff -type f -name ffmpeg | head -n 1)" /tools/ffmpeg/ffmpeg; \
    cp "$(find /tmp/ff -type f -name ffprobe | head -n 1)" /tools/ffmpeg/ffprobe; \
    chmod +x /tools/ffmpeg/ffmpeg /tools/ffmpeg/ffprobe; \
    rm -rf /tmp/ffmpeg.tar.xz /tmp/ff; \
    curl -fsSL --retry 3 "https://github.com/quickjs-ng/quickjs/releases/latest/download/${QJS_ASSET}" \
      -o /tools/qjs; \
    chmod +x /tools/qjs; \
    curl -fsSL --retry 3 "https://downloads.rclone.org/rclone-current-linux-${RCLONE_ARCH}.zip" \
      -o /tmp/rclone.zip; \
    unzip -q /tmp/rclone.zip -d /tmp/rc; \
    cp "$(find /tmp/rc -type f -name rclone | head -n 1)" /tools/bin/rclone; \
    chmod +x /tools/bin/rclone; \
    rm -rf /tmp/rclone.zip /tmp/rc

# Stage 4: Minimal runtime image (Debian Bookworm Slim for yt-dlp glibc compatibility)
FROM debian:bookworm-slim AS runtime

ARG SIFT_VERSION=2.9.0
LABEL org.opencontainers.image.title="Sift (析流)" \
      org.opencontainers.image.description="Unified headless video, photo-post, cloud-drive, BitTorrent & Telegram downloader with Web/PWA UI and multi-target cloud sync" \
      org.opencontainers.image.url="https://github.com/kaii9/sift-download-every-link" \
      org.opencontainers.image.source="https://github.com/kaii9/sift-download-every-link" \
      org.opencontainers.image.licenses="GPL-3.0-only" \
      org.opencontainers.image.version="${SIFT_VERSION}"

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 1000 sift \
    && useradd --uid 1000 --gid 1000 --home-dir /data --no-create-home --shell /usr/sbin/nologin sift \
    && mkdir -p /app /data /downloads /config/rclone \
    && chown -R 1000:1000 /data /downloads /config/rclone

WORKDIR /app
COPY --from=go-builder /out/sift-engine /app/sift-engine
COPY --from=web-builder /src/desktop/dist /app/web
COPY --from=tools-fetcher /tools/yt-dlp /app/yt-dlp
COPY --from=tools-fetcher /tools/ffmpeg /app/ffmpeg
COPY --from=tools-fetcher /tools/qjs /app/qjs
COPY --from=tools-fetcher /tools/bin/rclone /usr/local/bin/rclone
COPY scripts/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

RUN chmod +x /app/sift-engine /app/yt-dlp/yt-dlp /app/ffmpeg/ffmpeg /app/ffmpeg/ffprobe /app/qjs /usr/local/bin/rclone /usr/local/bin/docker-entrypoint.sh

ENV LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    PYTHONUTF8=1 \
    PYTHONIOENCODING=utf-8 \
    TZ=Asia/Shanghai \
    SIFT_PORT=8787 \
    SIFT_DATA_DIR=/data \
    SIFT_DOWNLOAD_DIR=/downloads \
    RCLONE_CONFIG=/config/rclone/rclone.conf

EXPOSE 8787
VOLUME ["/data", "/downloads"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${SIFT_PORT:-8787}/api/auth/status" >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
