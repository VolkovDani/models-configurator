package status

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/VolkovDani/models-configurator/internal/manager"
)

func TestQueuePanel(t *testing.T) {
	for _, tc := range []struct{ root, prefix, lang, title, save string }{
		{"", "./", "en", "Request queue", "Save priorities"},
		{"/models/", "/models/", "ru", "Очередь запросов", "Сохранить приоритеты"},
	} {
		mux := http.NewServeMux()
		RegisterQueue(mux, tc.root)
		mux.Handle("/", New(manager.Config{}, tc.root))
		read := func(path string) *httptest.ResponseRecorder {
			t.Helper()
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("%s: %d", path, w.Code)
			}
			return w
		}
		if !strings.Contains(read("/?lang="+tc.lang).Body.String(), `href="`+tc.prefix+`queue?lang=`+tc.lang+`">`+tc.title) {
			t.Error("inventory missing localized queue link")
		}
		w := read("/queue?lang=" + tc.lang)
		if w.Header().Get("Content-Language") != tc.lang || !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self'") {
			t.Errorf("wrong queue headers: %v", w.Header())
		}
		for _, fragment := range []string{
			tc.title, tc.save, `src="` + tc.prefix + `queue.js"`, `src="` + tc.prefix + `theme.js"`,
			`data-api="` + tc.prefix + `api/queue"`, `href="` + tc.prefix + `history?lang=` + tc.lang + `"`,
			`id="requests"`, `id="stats"`, `id="priorities"`, "P95",
		} {
			if !strings.Contains(w.Body.String(), fragment) {
				t.Errorf("missing %q", fragment)
			}
		}
		_, rest, found := strings.Cut(w.Body.String(), `<script id="labels" type="application/json">`)
		raw, _, _ := strings.Cut(rest, "</script>")
		var labels map[string]string
		if !found || json.Unmarshal([]byte(raw), &labels) != nil || labels["requirement_analysis"] == "" || labels["waiting"] == "" {
			t.Errorf("missing queue labels: %s", raw)
		}
		script := read("/queue.js")
		if script.Body.Len() == 0 || !strings.Contains(script.Header().Get("Content-Type"), "javascript") {
			t.Fatal("missing queue script")
		}
	}
}
