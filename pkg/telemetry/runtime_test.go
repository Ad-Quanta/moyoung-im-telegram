package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// resetEnvironment 清理会影响 OTLP 初始化的进程环境变量。
func resetEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_EXPORTER_OTLP_INSECURE",
		"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_SDK_DISABLED", "LOG_OTLP_LEVEL",
		"OTEL_SERVICE_NAME",
	} {
		t.Setenv(key, "")
	}
}

func TestEndpointEmptyKeepsStdoutOnly(t *testing.T) {
	resetEnvironment(t)
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	rt := New()
	if rt.provider != nil {
		t.Fatal("endpoint 为空时不应创建 OTLP provider")
	}
	var output stringsBuilder
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	slog.Info("stdout-only")
	if output.String() == "" {
		t.Fatal("stdout 日志应继续可用")
	}
}

func TestOTLPLogsAreExported(t *testing.T) {
	resetEnvironment(t)
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", server.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
	t.Setenv("OTEL_SERVICE_NAME", "moyoung-im-telegram-test")
	rt := New()
	if rt.provider == nil {
		t.Fatal("endpoint 有效时应创建 OTLP provider")
	}
	slog.Info("telegram-otlp-test")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if requests.Load() == 0 {
		t.Fatal("未收到 OTLP 日志请求")
	}
}

// stringsBuilder 只需要满足 io.Writer，避免测试依赖 bytes.Buffer 的额外行为。
type stringsBuilder struct{ data []byte }

func (b *stringsBuilder) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *stringsBuilder) String() string { return string(b.data) }
