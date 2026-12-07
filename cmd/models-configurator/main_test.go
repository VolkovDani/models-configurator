package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VolkovDani/models-configurator/internal/manager"
)

func TestParallelRequestLimit(t *testing.T) {
	const key = "MODELS_MAX_PARALLEL_REQUESTS"
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if got, err := parallelRequestLimit(); got != 1 || err != nil {
		t.Fatalf("unset limit = %d, %v; want 1", got, err)
	}
	t.Setenv(key, "3")
	if got, err := parallelRequestLimit(); got != 3 || err != nil {
		t.Fatalf("configured limit = %d, %v; want 3", got, err)
	}
}

func TestServiceRejectsInvalidParallelRequestLimit(t *testing.T) {
	const key = "MODELS_MAX_PARALLEL_REQUESTS"
	for _, value := range []string{"", "0", "-1", "1.5", "many", "9999999999999999999999999"} {
		t.Run("value="+value, func(t *testing.T) {
			t.Setenv(key, value)
			_, err := service(manager.Config{Models: []manager.Model{}})
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("service error = %v; want an error naming %s", err, key)
			}
		})
	}
}

func TestServiceRoutes(t *testing.T) {
	t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "calls.jsonl"))
	t.Setenv("MODELS_MAX_PARALLEL_REQUESTS", "1")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("unexpected metadata request %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer up.Close()
	cfg := manager.Config{Models: []manager.Model{{Name: "test", Model: "model", Role: "chat", Provider: "openai-compatible", BaseURL: up.URL, Revision: "r1"}}}
	h, err := service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host, path string
		code       int
		body       string
	}{
		{"localhost", "/", 200, "Model inventory"},
		{"localhost", "/status", 200, "checked_at"},
		{"models-configurator", "/v1/models", 200, cfg.Models[0].ID()},
		{"unknown.example", "/v1/models", 403, ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+tc.host+tc.path, nil))
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body)
		}
	}
}

func TestServiceAccessErrors(t *testing.T) {
	t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "calls.jsonl"))
	t.Setenv("MODELS_MAX_PARALLEL_REQUESTS", "1")
	h, err := service(manager.Config{Models: []manager.Model{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		url     string
		headers http.Header
		body    string
	}{
		{
			name: "untrusted host before route lookup",
			url:  "http://other.example:8317/models",
			body: "Forbidden: Host must be localhost, models-configurator, a loopback address, or a configured hostname\n",
		},
		{
			name:    "duplicate origin",
			url:     "http://localhost:8317/v1/models",
			headers: http.Header{"Origin": {"http://localhost:8317", "http://localhost:8317"}},
			body:    "Forbidden: at most one Origin header is allowed\n",
		},
		{
			name:    "origin mismatch",
			url:     "http://localhost:8317/v1/models",
			headers: http.Header{"Origin": {"https://localhost:8317"}},
			body:    "Forbidden: Origin must match Host, including any port, and HTTPS requires a configured hostname\n",
		},
		{
			name:    "disallowed fetch context",
			url:     "http://localhost:8317/v1/models",
			headers: http.Header{"Sec-Fetch-Site": {"same-site"}},
			body:    "Forbidden: Sec-Fetch-Site must be same-origin or none when present\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.url, nil)
			for name, values := range tc.headers {
				r.Header[name] = values
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden || w.Body.String() != tc.body {
				t.Errorf("response = %d %q, want 403 %q", w.Code, w.Body.String(), tc.body)
			}
			if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", got)
			}
		})
	}
}
