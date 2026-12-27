#!/usr/bin/env bash
set -euo pipefail

DATA_DIR="${SIFT_DATA_DIR:-/data}"
DL_DIR="${SIFT_DOWNLOAD_DIR:-/downloads}"
PORT="${SIFT_PORT:-8787}"
HTTP_ADDR="${SIFT_HTTP_ADDR:-:${PORT}}"

export HOME="${DATA_DIR}"
export PYTHONUTF8=1
export PYTHONIOENCODING=utf-8

if [ -z "${SIFT_WEB_TOKEN:-}" ] && [ ! -f "${DATA_DIR}/remote-token.bin" ]; then
  echo "[sift] 提示：未设置 SIFT_WEB_TOKEN，引擎将自动生成加密令牌；推荐在环境变量中固定 SIFT_WEB_TOKEN 以便首次网页登录与重启复用。" >&2
fi

if [ "$(id -u)" -eq 0 ]; then
  PUID="${PUID:-1000}"
  PGID="${PGID:-1000}"
  mkdir -p "${DATA_DIR}" "${DL_DIR}" /config/rclone
  chown "${PUID}:${PGID}" "${DATA_DIR}" "${DL_DIR}" /config/rclone 2>/dev/null || true
  # Ensure existing metadata files inside /data are writable without recursively traversing /downloads.
  chown -R "${PUID}:${PGID}" "${DATA_DIR}" 2>/dev/null || true
  exec setpriv --reuid="${PUID}" --regid="${PGID}" --clear-groups \
    /app/sift-engine -headless -web-dir /app/web -http "${HTTP_ADDR}" -data "${DATA_DIR}" "$@"
fi

mkdir -p "${DATA_DIR}" "${DL_DIR}" 2>/dev/null || true
exec /app/sift-engine -headless -web-dir /app/web -http "${HTTP_ADDR}" -data "${DATA_DIR}" "$@"
