package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/VolkovDani/models-configurator/internal/history"
	"github.com/VolkovDani/models-configurator/internal/manager"
)

func TestPanelURLsStayUnderProxyPrefix(t *testing.T) {
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	t.Setenv("MODELS_HISTORY_PATH", historyPath)
	t.Setenv("MODELS_MAX_PARALLEL_REQUESTS", "1")
	t.Setenv("MODELS_SETTINGS_PATH", "")
	calls, err := history.Open(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	for range 51 {
		if err := calls.Record(history.Call{Profile: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	model := manager.Model{
		Name: "npu", Model: "Qwen", Role: "chat", Provider: "openvino-npu",
		BaseURL: "unix:///run/npu.sock", Digest: strings.Repeat("a", 64),
	}
	attributes := regexp.MustCompile(`\s(?:href|src|action)="([^"]+)"`)
	swaggerURL := regexp.MustCompile(`\burl:\s*(?:new URL\()?"([^"]+)"`)
	for _, mount := range []struct{ name, prefix, configuredPath string }{
		{"standalone", "", ""},
		{"proxied", "/models-configurator", ""},
		{"configured-proxy", "/models-configurator", "/models-configurator"},
	} {
		t.Run(mount.name, func(t *testing.T) {
			t.Setenv("MODELS_UI_BASE_PATH", mount.configuredPath)
			handler, err := service(manager.Config{Models: []manager.Model{model}})
			if err != nil {
				t.Fatal(err)
			}
			mounted := handler
			if mount.prefix != "" {
				proxy := http.StripPrefix(mount.prefix, handler)
				mounted = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == mount.prefix {
						// The gateway forwards a bare mount path as the upstream root.
						r = r.Clone(r.Context())
						r.URL.Path = "/"
						handler.ServeHTTP(w, r)
						return
					}
					proxy.ServeHTTP(w, r)
				})
			}
			read := func(method, path string, status int) (*url.URL, []byte) {
				t.Helper()
				request := httptest.NewRequest(method, "http://models-configurator"+path, nil)
				response := httptest.NewRecorder()
				mounted.ServeHTTP(response, request)
				if response.Code != status {
					t.Fatalf("%s %s returned %d, want %d", method, path, response.Code, status)
				}
				return request.URL, response.Body.Bytes()
			}
			type portalPage struct {
				method, path string
				status       int
				links        []string
			}
			pages := []portalPage{
				{"GET", "/", 200, []string{"/theme.js", "/theme.css", "/docs/", "/settings", "/history"}},
				{"GET", "/settings", 200, []string{"/theme.js", "/theme.css", "/", "/settings", "/settings/npu"}},
				{"POST", "/settings/npu", 400, []string{"/theme.js", "/theme.css", "/", "/settings", "/settings/npu"}},
				{"GET", "/history", 200, []string{"/theme.js", "/theme.css", "/", "/history", "/history.js", "/history-chart.js"}},
				{"GET", "/docs/", 200, []string{"/docs/swagger-ui.css", "/docs/swagger-ui-bundle.js", "/docs/swagger-initializer.js"}},
			}
			if mount.configuredPath != "" {
				bareHome := pages[0]
				bareHome.path = ""
				pages = append(pages, bareHome)
			}
			for _, page := range pages {
				base, body := read(page.method, mount.prefix+page.path, page.status)
				paths := make(map[string]bool)
				for _, match := range attributes.FindAllSubmatch(body, -1) {
					resolved, err := base.Parse(string(match[1]))
					if err != nil {
						t.Fatal(err)
					}
					if resolved.Host != base.Host || !strings.HasPrefix(resolved.Path, mount.prefix+"/") {
						t.Errorf("%s references %s outside its mount", base.Path, resolved)
					}
					paths[resolved.Path] = true
				}
				for _, link := range page.links {
					if !paths[mount.prefix+link] {
						t.Errorf("%s lacks a link to %s", base.Path, mount.prefix+link)
					}
					if strings.HasSuffix(link, ".js") || strings.HasSuffix(link, ".css") {
						read(http.MethodGet, mount.prefix+link, 200)
					}
				}
			}
			if mount.configuredPath != "" {
				request := httptest.NewRequest(http.MethodGet, "http://models-configurator"+mount.prefix+"/docs?lang=ru", nil)
				response := httptest.NewRecorder()
				mounted.ServeHTTP(response, request)
				if location := response.Header().Get("Location"); response.Code != http.StatusTemporaryRedirect || location != mount.prefix+"/docs/?lang=ru" {
					t.Errorf("Swagger redirect = %d %q", response.Code, location)
				}
			}

			pageURL, _ := url.Parse("http://models-configurator" + mount.prefix + "/docs/")
			_, initializer := read("GET", mount.prefix+"/docs/swagger-initializer.js", 200)
			match := swaggerURL.FindSubmatch(initializer)
			if match == nil {
				t.Fatal("Swagger initializer lacks a spec URL")
			}
			specURL, err := pageURL.Parse(string(match[1]))
			if err != nil || specURL.Path != mount.prefix+"/openapi.json" {
				t.Fatalf("Swagger spec URL = %v, %v", specURL, err)
			}
			_, body := read("GET", specURL.Path, 200)
			var spec struct{ Servers []struct{ URL string } }
			if err := json.Unmarshal(body, &spec); err != nil || len(spec.Servers) != 1 {
				t.Fatalf("Swagger spec must describe one server: %v", err)
			}
			server, err := specURL.Parse(spec.Servers[0].URL)
			if err != nil || server.Path != mount.prefix+"/" {
				t.Fatalf("Swagger API URL = %v, %v", server, err)
			}
			read("GET", server.Path+"v1/models", 200)
		})
	}
}

func TestServiceRejectsInvalidUIBasePath(t *testing.T) {
	for _, path := range []string{"models-configurator", "//unknown.example", "/one/../two", "/one?two", "/one%2ftwo"} {
		t.Run(path, func(t *testing.T) {
			t.Setenv("MODELS_UI_BASE_PATH", path)
			t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "history.jsonl"))
			_, err := service(manager.Config{Models: []manager.Model{}})
			if err == nil || !strings.Contains(err.Error(), "MODELS_UI_BASE_PATH") {
				t.Errorf("service error = %v, want invalid MODELS_UI_BASE_PATH", err)
			}
		})
	}
}
