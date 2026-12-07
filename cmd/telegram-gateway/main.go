package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gateway"
)

func main() {
	if err := run(); err != nil {
		slog.Error("Telegram Gateway 退出", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	apiID, _ := strconv.Atoi(os.Getenv("TELEGRAM_API_ID"))
	dataDir := os.Getenv("TELEGRAM_DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	service, err := gateway.New(ctx, gateway.Config{
		APIID: apiID, APIHash: os.Getenv("TELEGRAM_API_HASH"),
		DataDir: dataDir, Token: os.Getenv("TELEGRAM_GATEWAY_TOKEN"),
		RouterURL: os.Getenv("TELEGRAM_ROUTER_URL"), RouterToken: os.Getenv("TELEGRAM_ROUTER_TOKEN"),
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
