#!/bin/sh
set -eu

if [ -z "${GID:-}" ]; then
  GID="${UID:-1337}"
fi

BINARY_NAME=/usr/bin/mautrix-telegram

# 授权文件只允许运行用户访问，Gateway 不再生成 Matrix registration 文件。
mkdir -p "${TELEGRAM_DATA_DIR:-/data}"
chown -R "$UID:$GID" "${TELEGRAM_DATA_DIR:-/data}"

exec su-exec "$UID:$GID" "$BINARY_NAME"
