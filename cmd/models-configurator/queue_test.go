package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VolkovDani/models-configurator/internal/manager"
)

func TestQueuePrioritySettingsSurviveRestart(t *testing.T) {
	t.Setenv("MODELS_HISTORY_PATH", filepath.Join(t.TempDir(), "history.jsonl"))
	t.Setenv("MODELS_SETTINGS_PATH", "")
	start := func() http.Handler {
		h, err := service(manager.Config{Models: []manager.Model{}})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := start()
	load := func() map[string]int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/api/queue", nil))
		var data struct{ Priorities map[string]int }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
			t.Fatal(w.Body.String())
		}
		return data.Priorities
	}
	save := func(p map[string]int, origin string, want int) {
		body, _ := json.Marshal(map[string]any{"priorities": p})
		r := httptest.NewRequest("PUT", "http://localhost/api/queue/priorities", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
	}
	p := load()
	p["process_graph"] = 93
	save(p, "http://example.org", 403)
	save(p, "http://localhost", 204)
	p["semantic_search"] = 90
	save(p, "http://localhost", 400)
	p["semantic_search"] = 100
	p["chat"] = 100
	save(p, "http://localhost", 400)
	h = start()
	p = load()
	if p["process_graph"] != 93 || p["semantic_search"] != 100 || p["chat"] != 60 {
		t.Fatal(p)
	}
}
