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
