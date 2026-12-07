package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/VolkovDani/models-configurator/internal/manager"
)

func TestServiceRequestLogging(t *testing.T) {
	t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "history.jsonl"))
	logFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	originalStderr := os.Stderr
	os.Stderr = logFile
	t.Cleanup(func() {
		os.Stderr = originalStderr
		logFile.Close()
	})

	handler, err := service(manager.Config{Models: []manager.Model{}})
	if err != nil {
		t.Fatal(err)
	}
	const secret = "private-canary"
	cases := []struct {
		name, method, url string
		header            http.Header
		logMethod, route  string
		status            int
		reason            string
	}{
		{"model listing", "GET", "/v1/models?token=" + secret, http.Header{"X-Request-Id": {secret}}, "GET", "/v1/models", 200, ""},
		{"invalid body", "POST", "/v1/chat/completions", http.Header{"X-Request-Id": {"invalid " + secret}}, "POST", "/v1/chat/completions", 400, ""},
		{"unknown route", "GET", "/" + secret, http.Header{"X-Request-Id": {strings.Repeat("z", 65)}}, "GET", "unmatched", 404, ""},
		{"unknown method", secret, "/v1/models", nil, "OTHER", "/v1/models", 405, ""},
		{"docs subtree", "GET", "/docs/" + secret, http.Header{"X-Request-Id": {secret, "second-id"}}, "GET", "/docs/", 404, ""},
		{"untrusted host", "GET", "http://" + secret + ".example/v1/models", nil, "GET", "/v1/models", 403, "untrusted_host"},
		{"duplicate origin", "GET", "/v1/models", http.Header{"Origin": {"http://models-configurator", "https://" + secret + ".example"}}, "GET", "/v1/models", 403, "duplicate_origin"},
		{"origin mismatch", "GET", "/v1/models", http.Header{"Origin": {"https://" + secret + ".example"}}, "GET", "/v1/models", 403, "origin_mismatch"},
		{"fetch context", "GET", "/v1/models", http.Header{"Sec-Fetch-Site": {secret}}, "GET", "/v1/models", 403, "invalid_fetch_site"},
	}
	ids := make([]string, len(cases))
	validIDPattern := regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	seen := make(map[string]bool)
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.url
			if strings.HasPrefix(target, "/") {
				target = "http://models-configurator" + target
			}
			r := httptest.NewRequest(tc.method, target, strings.NewReader(secret))
			for key, values := range tc.header {
				r.Header[key] = values
			}
			r.Header.Set("Authorization", "Bearer "+secret)
			r.Header.Set("Cookie", "secret="+secret)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Errorf("response status = %d, want %d", w.Code, tc.status)
			}
			id := w.Header().Get("X-Request-ID")
			if !validIDPattern.MatchString(id) || seen[id] || id == r.Header.Get("X-Request-ID") {
				t.Errorf("response request ID = %q, want a unique server-generated ID", id)
			}
			seen[id] = true
			ids[i] = id
		})
	}

	if _, err := logFile.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	logged, err := io.ReadAll(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logged), secret) {
		t.Fatal("request data leaked into stderr")
	}
	decoder := json.NewDecoder(strings.NewReader(string(logged)))
	for i, tc := range cases {
		var entry struct {
			Message    string `json:"msg"`
			Service    string `json:"service"`
			Method     string `json:"method"`
			Route      string `json:"route"`
			Status     int    `json:"status"`
			DurationMS *int64 `json:"duration_ms"`
			ID         string `json:"request_id"`
			Reason     string `json:"reason"`
		}
		if err := decoder.Decode(&entry); err != nil {
			t.Fatalf("%s: read request event: %v", tc.name, err)
		}
		if entry.Message != "http_request" || entry.Service != "models-configurator" || entry.Method != tc.logMethod || entry.Route != tc.route || entry.Status != tc.status || entry.ID != ids[i] || entry.Reason != tc.reason || entry.DurationMS == nil || *entry.DurationMS < 0 {
			t.Errorf("%s: unexpected request log %+v", tc.name, entry)
		}
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		t.Fatalf("expected one event per request, got extra stderr output (%v)", err)
	}
}

func TestRequestLoggingAbortedHandler(t *testing.T) {
	var logged strings.Builder
	handler := logRequests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}), slog.New(slog.NewJSONHandler(&logged, nil)))
	func() {
		defer func() {
			if got := recover(); got != http.ErrAbortHandler {
				t.Errorf("handler panic = %v, want http.ErrAbortHandler", got)
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/status", nil))
	}()
	var event struct {
		Status int    `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(logged.String()), &event); err != nil {
		t.Fatal(err)
	}
	if event.Status != 0 || event.Reason != "handler_aborted" {
		t.Errorf("aborted handler log = %+v, want status 0 and reason handler_aborted", event)
	}
}

func TestChatFailureLogsSafeProviderDiagnostics(t *testing.T) {
	cases := []struct {
		name, payload, code, reason string
		status, upstream            int
	}{
		{"length without answer", `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":null,"reasoning":"private-canary"}}]}`,
			"OUTPUT_TOKEN_LIMIT", "completion_limit_before_answer", http.StatusOK, http.StatusOK},
		{"provider refusal", `{"error":{"message":"private-canary"}}`, "PROVIDER_HTTP_400", "upstream_http_error", http.StatusBadRequest, http.StatusBadRequest},
		{"malformed JSON", `{"private-canary"`, "INVALID_OUTPUT", "invalid_upstream_json", http.StatusOK, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.payload)
			}))
			defer upstream.Close()
			model := manager.Model{Name: "test", Provider: "vllm", Role: "chat", Model: "fixture-chat", Revision: "r1", BaseURL: upstream.URL + "/v1"}
			handler, err := manager.New(manager.Config{Models: []manager.Model{model}})
			if err != nil {
				t.Fatal(err)
			}
			var logs strings.Builder
			handler = logRequests(handler, slog.New(slog.NewJSONHandler(&logs, nil)))
			input := `{"model":` + strconv.Quote(model.ID()) + `,"messages":[{"role":"user","content":"test"}]}`
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(input)))
			wantBody := `{"error":{"code":"` + tc.code + `","message":"model provider failed"}}`
			if w.Code != http.StatusBadGateway || strings.TrimSpace(w.Body.String()) != wantBody {
				t.Errorf("response = %d %s, want 502 with body %s", w.Code, w.Body, wantBody)
			}
			if strings.Contains(logs.String()+w.Body.String(), "private-canary") {
				t.Fatal("provider data leaked into diagnostics")
			}
			var event struct {
				Reason         string `json:"reason"`
				UpstreamStatus int    `json:"upstream_status"`
			}
			if err := json.Unmarshal([]byte(logs.String()), &event); err != nil || event.Reason != tc.reason || event.UpstreamStatus != tc.upstream {
				t.Errorf("log = %+v (%v), want reason %s and upstream status %d", event, err, tc.reason, tc.upstream)
			}
		})
	}
}
