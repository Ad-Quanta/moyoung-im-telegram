#!/bin/sh
set -eu

# 独立 Gateway 直接构建当前自管理仓库的运行入口。
go build -trimpath -ldflags "-s -w" -o mautrix-telegram ./cmd/telegram-gateway
