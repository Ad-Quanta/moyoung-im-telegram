package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
)


type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}

func accessLogLevel(method, path string, status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status >= 400:
		return slog.LevelWarn
	case method == http.MethodGet && status < 400 && (path == "/ready" || path == "/health" || strings.HasPrefix(path, "/internal/v1/bindings/")):
		// 绑定状态探测与容器健康检查的成功请求量较大，降为 Debug 避免污染 Info 日志。
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}

func withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		slog.Log(r.Context(), accessLogLevel(r.Method, r.URL.Path, status), "http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(started).Milliseconds(),
		)
	})
}

// Handler 提供内网授权接口。绑定 ID 由 Router 生成并随每次调用传入。
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", health)
	mux.HandleFunc("GET /ready", health)
	private := http.NewServeMux()
	private.HandleFunc("POST /internal/v1/bindings/{id}/login", s.startLogin)
	private.HandleFunc("GET /internal/v1/bindings/{id}", s.status)
	private.HandleFunc("POST /internal/v1/bindings/{id}/password", s.password)
	private.HandleFunc("POST /internal/v1/bindings/{id}/media", s.downloadMedia)
	private.HandleFunc("POST /internal/v1/bindings/{id}/send", s.sendMessage)
	private.HandleFunc("DELETE /internal/v1/bindings/{id}", s.logout)
	// Gateway 只在 Docker 内网提供绑定接口。
	mux.Handle("/internal/", private)
	return withAccessLog(mux)
}

func health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (s *Service) startLogin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !bindingIDPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "无效的绑定 ID")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		writeError(w, http.StatusServiceUnavailable, "服务正在退出")
		return
	}
	if a := s.accounts[id]; a != nil {
		status := a.snapshot()
		select {
		case <-a.done:
			if status.Profile != nil || status.State == disconnected {
				writeJSON(w, http.StatusOK, status)
				return
			}
		default:
			writeJSON(w, http.StatusOK, status)
			return
		}
	}
	if err := os.MkdirAll(filepath.Join(s.cfg.DataDir, id), 0700); err != nil {
		writeError(w, http.StatusInternalServerError, "创建授权目录失败")
		return
	}
	writeJSON(w, http.StatusAccepted, s.launch(id, nil).snapshot())
}

func (s *Service) find(w http.ResponseWriter, r *http.Request) *account {
	id := r.PathValue("id")
	if !bindingIDPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "无效的绑定 ID")
		return nil
	}
	s.mu.Lock()
	a := s.accounts[id]
	s.mu.Unlock()
	return a
}

func (s *Service) status(w http.ResponseWriter, r *http.Request) {
	a := s.find(w, r)
	if a != nil {
		writeJSON(w, http.StatusOK, a.snapshot())
	} else if bindingIDPattern.MatchString(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "绑定不存在")
	}
}

func (s *Service) password(w http.ResponseWriter, r *http.Request) {
	a := s.find(w, r)
	if a == nil {
		if bindingIDPattern.MatchString(r.PathValue("id")) {
			writeError(w, http.StatusNotFound, "绑定不存在")
		}
		return
	}
	if a.snapshot().State != waitingInput {
		writeError(w, http.StatusConflict, "当前绑定不需要二步验证密码")
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Password == "" || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "请输入二步验证密码")
		return
	}
	attempt := passwordAttempt{value: input.Password, result: make(chan error, 1)}
	select {
	case a.passwords <- attempt:
	case <-a.done:
		writeError(w, http.StatusConflict, "登录已结束")
		return
	case <-r.Context().Done():
		return
	default:
		writeError(w, http.StatusConflict, "验证正在处理，请刷新登录状态")
		return
	}
	select {
	case err := <-attempt.result:
		switch {
		case err == nil:
			w.WriteHeader(http.StatusAccepted)
		case tgerr.Is(err, "PASSWORD_HASH_INVALID"):
			writeError(w, http.StatusBadRequest, "二步验证密码错误")
		default:
			writeError(w, http.StatusBadGateway, "Telegram 验证失败")
		}
	case <-r.Context().Done():
	}
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	a := s.find(w, r)
	id := r.PathValue("id")
	if a == nil {
		if bindingIDPattern.MatchString(id) {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	// 同一绑定的注销串行执行，防止清理时有新连接重新创建授权文件。
	a.logoutMu.Lock()
	defer a.logoutMu.Unlock()
	a.mu.Lock()
	client, current := a.client, a.status
	a.mu.Unlock()
	if current.Profile != nil && current.State != disconnected && current.State != failed {
		if client == nil {
			writeError(w, http.StatusConflict, "Telegram 连接尚未恢复")
			return
		}
		if _, err := client.API().AuthLogOut(r.Context()); err != nil && !tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "SESSION_REVOKED") {
			writeError(w, http.StatusBadGateway, "Telegram 注销失败")
			return
		}
	}
	a.setState(disconnected)
	a.cancel()
	<-a.done
	// 只删除该绑定的已知文件，授权工作线程退出后才可以清理。
	for _, name := range []string{"profile.json", "session.json"} {
		if err := os.Remove(filepath.Join(a.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			writeError(w, http.StatusInternalServerError, "清理授权失败")
			return
		}
	}
	s.mu.Lock()
	if s.accounts[id] == a {
		delete(s.accounts, id)
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// acquireSlot 在读取大请求前限制并发。满载时立即返回，避免堆积等待的 HTTP 请求。
func acquireSlot(w http.ResponseWriter, slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "Telegram Gateway 当前请求过多，请稍后重试")
		return false
	}
}
