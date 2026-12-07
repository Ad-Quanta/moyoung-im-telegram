FROM golang:1-alpine3.24 AS builder

RUN apk add --no-cache ca-certificates

COPY . /build
WORKDIR /build
# Gateway 只使用 Go 实现的协议和媒体上传下载。
RUN CGO_ENABLED=0 ./build.sh

FROM alpine:3.24

ENV UID=1337 \
    GID=1337 \
    TELEGRAM_DATA_DIR=/data

RUN apk add --no-cache su-exec ca-certificates curl

COPY --from=builder /build/mautrix-telegram /usr/bin/mautrix-telegram
COPY --from=builder /build/docker-run.sh /docker-run.sh

VOLUME /data

CMD ["/docker-run.sh"]
