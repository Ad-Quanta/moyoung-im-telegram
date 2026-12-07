# moyoung-im-telegram

这是面向 moyoung-im 收件箱模式的 Telegram Gateway。仓库保留 Telegram MTProto、登录、媒体和协议解析能力，运行时通过内网接口向 im-router 提供账号和消息能力。

## 必要环境变量

- `TELEGRAM_API_ID` Telegram 应用 ID
- `TELEGRAM_API_HASH` Telegram 应用 Hash
- `TELEGRAM_TOKENS_PATH` 与 im-router 共用的令牌 YAML 路径
- `TELEGRAM_DATA_DIR` Telegram 授权文件目录，默认 `/data`
- `TELEGRAM_LISTEN_ADDR` HTTP 监听地址，默认 `:29317`
- `TELEGRAM_ROUTER_URL` im-router 地址，例如 `http://im-router:8080`
令牌 YAML 包含 `gateway_token` 和 `router_token`。前者用于 im-router 调用 Gateway，后者用于 Gateway 推送 Inbox 事件。主项目 Compose 会挂载 `runtime-config/im-router/telegram-tokens.yaml` 并设置路径。

## OpenTelemetry 日志

Gateway 保留容器本地日志，并可批量发送日志到 OTLP Collector。部署时由主仓的 `runtime-config/otel.env` 提供采集地址和 `LOG_OTLP_LEVEL`，Compose 固定服务名 `moyoung-im-telegram`。HTTP/protobuf 为默认协议，也支持 gRPC。采集地址留空、`OTEL_SDK_DISABLED=true` 或 `LOG_OTLP_LEVEL=off` 时仅写本地日志。

## 健康检查

- `GET /health`
- `GET /ready`

## 内网接口

所有 `/internal/` 接口都要求：

```text
Authorization: Bearer <gateway_token>
```

当前接口：

- `POST /internal/v1/bindings/{id}/login`
- `GET /internal/v1/bindings/{id}`
- `POST /internal/v1/bindings/{id}/password`
- `POST /internal/v1/bindings/{id}/send` 发送文字、图片或 OGG 语音。
- `POST /internal/v1/bindings/{id}/media` 读取当前绑定消息里的图片或音频。下载上限为 20 MiB。
- `DELETE /internal/v1/bindings/{id}`

Gateway 向 `${TELEGRAM_ROUTER_URL}/internal/telegram/events` 推送已授权绑定的新消息。事件失败时按指数退避重试，单个绑定最多缓存 1000 条事件。

绑定 ID 使用 UUID 格式。二维码、登录状态和授权资料都按绑定目录隔离。

## 连接与资源限制

- 已授权的绑定保持 MTProto 长连接。查询绑定状态仅读取本地快照。进程重启后，各已保存绑定在 15 秒内错开恢复。
- Gateway 重建客户端采用带随机抖动的指数退避，基准间隔从 5 秒逐步增至 2 分钟。授权失效时停止重建；重建前会遵守 Telegram 返回的 `FLOOD_WAIT` 时间。
- 单实例最多同时处理 4 个下载请求、8 个发送请求和 16 个向 Router 发出的事件请求。下载或发送满载时 Gateway 返回 HTTP 429。
- 每绑定的事件队列在内存中保存最多 1000 条事件。队列满时丢弃新事件并汇总记录，单条事件最多尝试投递 8 次。
