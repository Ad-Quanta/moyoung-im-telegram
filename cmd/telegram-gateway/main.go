package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gateway"
	"go.mau.fi/mautrix-telegram/pkg/telemetry"
)

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() (runErr error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// OTLP 是容器本地日志之外的额外出口；初始化失败不会阻止 Gateway 启动。
	rt := telemetry.New()
	defer func() {
		// 先记录退出原因，再关闭批处理 exporter，保证启动失败也能上报。
		if runErr != nil {
			slog.Error("Telegram Gateway 退出", "error", runErr)
		}
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := rt.Shutdown(shutdown); err != nil {
			slog.Warn("OTLP 日志刷新失败", "error", err)
		}
	}()
	// 在读取授权卷或启动 HTTP 之前报告缺少的 Telegram 应用凭据。
	apiID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("TELEGRAM_API_ID")), 10, 32)
	if err != nil || apiID <= 0 {
		return errors.New("TELEGRAM_API_ID 必须为有效的正整数")
	}
	apiHash := strings.TrimSpace(os.Getenv("TELEGRAM_API_HASH"))
	if apiHash == "" {
		return errors.New("必须配置 TELEGRAM_API_HASH")
	}
	dataDir := os.Getenv("TELEGRAM_DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	service, err := gateway.New(ctx, gateway.Config{
		APIID: int(apiID), APIHash: apiHash,
		DataDir:   dataDir,
		RouterURL: os.Getenv("TELEGRAM_ROUTER_URL"),
	})
	if err != nil {
		return err
	}
	defer service.Close()
	addr := os.Getenv("TELEGRAM_LISTEN_ADDR")
	if addr == "" {
		addr = ":29317"
	}
	server := &http.Server{Addr: addr, Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second}
	exit := make(chan error, 1)
	go func() { exit <- server.ListenAndServe() }()
	slog.Info("Telegram Gateway 启动", "addr", addr)
	select {
	case err := <-exit:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		defer server.Close()
		return server.Shutdown(shutdown)
	}
}
