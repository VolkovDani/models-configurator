package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VolkovDani/models-configurator/internal/manager"
)

func TestLocalAccess(t *testing.T) {
	for _, tc := range []struct {
		host, origin, site string
		allowed            bool
	}{
		{"127.0.0.1:8317", "", "", true},
		{"[::1]:8317", "", "", true},
		{"models-configurator:8317", "", "", true},
		{"localhost:8317", "http://localhost:8317", "same-origin", true},
		{"untrusted.example:8317", "", "", false},
		{"localhost:8317", "http://untrusted.example", "", false},
		{"localhost:8317", "http://localhost:1234", "", false},
		{"localhost:8317", "null", "", false},
		{"localhost:8317", "", "cross-site", false},
		{"localhost:8317", "", "same-site", false},
	} {
		r := httptest.NewRequest("GET", "http://"+tc.host+"/", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		localAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}), nil).ServeHTTP(w, r)
		if got := w.Code; tc.allowed && got != 204 || !tc.allowed && got != 403 {
			t.Errorf("%+v: status %d", tc, got)
		}
	}
}

func TestServiceConfiguredHosts(t *testing.T) {
	t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "calls.jsonl"))
	t.Setenv("MODELS_ALLOWED_HOSTS", " Models.Example.test , extra.example.test ")
	handler, err := service(manager.Config{Models: []manager.Model{}})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, host, forwardedHost, site string
		origins                         []string
		want                            int
	}{
		{name: "configured host over HTTPS", host: "models.example.test", site: "same-origin", origins: []string{"https://models.example.test"}, want: http.StatusOK},
		{name: "configured host over HTTP", host: "MODELS.example.test:8080", origins: []string{"http://models.example.test:8080"}, want: http.StatusOK},
		{name: "second configured host", host: "extra.example.test", want: http.StatusOK},
		{name: "default service host", host: "models-configurator", want: http.StatusOK},
		{name: "default IPv6 loopback", host: "[::1]:8317", origins: []string{"http://[::1]:8317"}, want: http.StatusOK},
		{name: "unconfigured host", host: "other.example.test", want: http.StatusForbidden},
		{name: "subdomain", host: "child.models.example.test", want: http.StatusForbidden},
		{name: "forwarded host", host: "other.example.test", forwardedHost: "models.example.test", want: http.StatusForbidden},
		{name: "other configured origin", host: "models.example.test", origins: []string{"https://extra.example.test"}, want: http.StatusForbidden},
		{name: "origin port mismatch", host: "models.example.test:8443", origins: []string{"https://models.example.test"}, want: http.StatusForbidden},
		{name: "duplicate origin", host: "models.example.test", origins: []string{"https://models.example.test", "https://models.example.test"}, want: http.StatusForbidden},
		{name: "cross-site", host: "models.example.test", site: "cross-site", want: http.StatusForbidden},
		{name: "default origin scheme", host: "localhost", origins: []string{"https://localhost"}, want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			request.Host = tc.host
			request.Header.Set("X-Forwarded-Host", tc.forwardedHost)
			request.Header.Set("Sec-Fetch-Site", tc.site)
			for _, origin := range tc.origins {
				request.Header.Add("Origin", origin)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Errorf("response status = %d, want %d", response.Code, tc.want)
			}
		})
	}
}

func TestServiceRejectsInvalidConfiguredHosts(t *testing.T) {
	t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "calls.jsonl"))
	for _, value := range []string{"*.example.test", "https://models.example.test", "models.example.test:8317", "models.example.test/ui", "-models.example.test", "models.example.test, "} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("MODELS_ALLOWED_HOSTS", value)
			_, err := service(manager.Config{Models: []manager.Model{}})
			if err == nil || !strings.Contains(err.Error(), "MODELS_ALLOWED_HOSTS") {
				t.Fatalf("service error = %v, want invalid MODELS_ALLOWED_HOSTS", err)
			}
		})
	}
}
