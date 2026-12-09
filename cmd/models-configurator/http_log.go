package main

import (
	"crypto/rand"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

func logRequests(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		id := rand.Text()
		w.Header().Set("X-Request-ID", id)
		response := &requestLogWriter{ResponseWriter: w}
		completed := false
		defer func() {
			status := response.status
			if !completed {
				response.reason = "handler_aborted"
			} else if status == 0 {
				status = http.StatusOK
			}
			attrs := []slog.Attr{
				slog.String("service", "models-configurator"),
				slog.String("method", requestLogMethod(r.Method)),
				slog.String("route", requestLogRoute(r.URL.Path)),
				slog.Int("status", status),
				slog.Int64("duration_ms", time.Since(started).Milliseconds()),
				slog.String("request_id", id),
			}
			if response.reason != "" {
				attrs = append(attrs, slog.String("reason", response.reason))
			}
			if response.upstreamStatus != 0 {
				attrs = append(attrs, slog.Int("upstream_status", response.upstreamStatus))
			}
			logger.LogAttrs(r.Context(), slog.LevelInfo, "http_request", attrs...)
		}()
		next.ServeHTTP(response, r)
		completed = true
	})
}

func requestLogMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	default:
		return "OTHER"
	}
}

func requestLogRoute(path string) string {
	switch path {
	case "/", "/queue", "/queue.js", "/api/queue", "/api/queue/priorities", "/status", "/settings", "/settings/npu", "/history", "/history.json",
		"/history.js", "/history-chart.js", "/history-chart-licenses.txt", "/theme.css", "/theme.js",
		"/docs", "/openapi.json", "/v1/models", "/v1/chat/completions", "/v1/chat/token-count",
		"/v1/embeddings", "/v1/decisions", "/v1/bge-m3/encode":
		return path
	}
	if strings.HasPrefix(path, "/docs/") {
		return "/docs/"
	}
	return "unmatched"
}

type requestLogWriter struct {
	http.ResponseWriter
	status         int
	reason         string
	upstreamStatus int
}

func (w *requestLogWriter) LogChatFailure(reason string, upstreamStatus int) {
	w.reason = reason
	w.upstreamStatus = upstreamStatus
}

func (w *requestLogWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *requestLogWriter) WriteHeader(status int) {
	if w.status == 0 && (status >= 200 || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *requestLogWriter) Write(data []byte) (int, error) {
	w.recordImplicitStatus()
	return w.ResponseWriter.Write(data)
}

func (w *requestLogWriter) FlushError() error {
	err := http.NewResponseController(w.Unwrap()).Flush()
	if err == nil {
		w.recordImplicitStatus()
	}
	return err
}

func (w *requestLogWriter) recordImplicitStatus() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
}
