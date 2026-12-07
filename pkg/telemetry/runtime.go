// Package telemetry 为独立 Telegram Gateway 初始化 OTLP 日志出口。
package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
)

const (
	defaultServiceName            = "moyoung-im-telegram"
	disabledLevel      slog.Level = 128
)

// Runtime 持有 OTLP 日志 SDK；endpoint 为空或显式关闭时 provider 为 nil。
type Runtime struct {
	provider *sdklog.LoggerProvider
}

// New 为本地 slog 日志增加可选的 OTLP 批量出口。
func New() *Runtime {
	rt := &Runtime{}
	level := levelFromEnv()
	if sdkDisabled() || !endpointConfigured() || level == disabledLevel {
		return rt
	}
	exporter, err := newExporter(context.Background())
	if err != nil {
		slog.Error("OTLP 日志初始化失败", "error", err)
		return rt
	}

	name := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	if name == "" {
		name = defaultServiceName
	}
	// 保留部署环境等资源属性，并用服务自己的名称覆盖共享配置。
	res, _ := resource.Merge(resource.Default(), resource.NewSchemaless(semconv.ServiceName(name)))
	rt.provider = sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
		sdklog.WithResource(res),
	)

	// 使用独立的 stderr handler，避免 slog 与标准库 log 互相调用。
	local := slog.NewTextHandler(os.Stderr, nil)
	otlp := otelslog.NewHandler(name, otelslog.WithLoggerProvider(rt.provider))
	slog.SetDefault(slog.New(slog.NewMultiHandler(local, &levelFilter{level: level, next: otlp})))
	return rt
}

// Shutdown 刷新尚未发送的 OTLP 日志并释放 exporter。
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil || r.provider == nil {
		return nil
	}
	return r.provider.Shutdown(ctx)
}

// levelFilter 让日志出口只接受配置阈值以上的记录。
type levelFilter struct {
	level slog.Level
	next  slog.Handler
}

func (f *levelFilter) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= f.level && f.next.Enabled(ctx, level)
}

func (f *levelFilter) Handle(ctx context.Context, record slog.Record) error {
	if level := record.Level; level < f.level {
		return nil
	}
	return f.next.Handle(ctx, record)
}

func (f *levelFilter) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &levelFilter{level: f.level, next: f.next.WithAttrs(attrs)}
}

func (f *levelFilter) WithGroup(name string) slog.Handler {
	return &levelFilter{level: f.level, next: f.next.WithGroup(name)}
}

func newExporter(ctx context.Context) (sdklog.Exporter, error) {
	// 日志专用协议优先于共享协议。
	protocol := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL"))
	if protocol == "" {
		protocol = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
	}
	switch strings.ToLower(protocol) {
	case "", "http/protobuf", "http":
		return otlploghttp.New(ctx)
	case "grpc":
		return otlploggrpc.New(ctx)
	default:
		return nil, errors.New("OTLP 日志协议只支持 http/protobuf 或 grpc")
	}
}

func endpointConfigured() bool {
	return strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT")) != "" ||
		strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != ""
}

func sdkDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func levelFromEnv() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LOG_OTLP_LEVEL"))) {
	case "off", "none", "disabled":
		return disabledLevel
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
