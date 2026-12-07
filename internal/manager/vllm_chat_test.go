package manager

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Load through the same strict JSON configuration path used at startup.
func loadModelWithField(t *testing.T, model Model, key, value string) (Config, error) {
	t.Helper()
	payload, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	if value != "" {
		fields[key] = json.RawMessage(value)
	}
	data, err := json.Marshal(map[string]any{"models": []map[string]json.RawMessage{fields}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(path)
}

func TestVLLMChatCompletionLimitConfig(t *testing.T) {
	chat := Model{Name: "test", Provider: VLLMProvider, BaseURL: "http://localhost:8000/v1", Model: "snapshot", Role: "chat", Revision: "r1"}
	embeddings, decision, compatible := chat, chat, chat
	embeddings.Role = "embeddings"
	decision.Role, decision.Revision = "decision", strings.Repeat("a", 40)
	compatible.Provider = "openai-compatible"
	for _, tc := range []struct {
		name  string
		model Model
		limit string
		valid bool
	}{
		{"minimum", chat, "1", true},
		{"above legacy maximum", chat, "32768", true},
		{"zero", chat, "0", false},
		{"negative", chat, "-1", false},
		{"fraction", chat, "1.5", false},
		{"string", chat, `"128"`, false},
		{"vLLM embeddings", embeddings, "128", false},
		{"vLLM decision", decision, "128", false},
		{"OpenAI-compatible chat", compatible, "128", false},
		{"Ollama chat", fixture("http://localhost:11434", "chat"), "128", false},
		{"OpenVINO NPU", npuModel("unix:///run/models-npu/runtime.sock"), "128", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.model.validate(); err != nil {
				t.Fatalf("test profile without limit is invalid: %v", err)
			}
			cfg, err := loadModelWithField(t, tc.model, "max_completion_tokens", tc.limit)
			if (err == nil) != tc.valid {
				t.Fatalf("loading limit %s: %v, want valid=%t", tc.limit, err, tc.valid)
			}
			if tc.valid && cfg.Models[0].ID() != tc.model.ID() {
				t.Fatal("changing the completion limit changed the profile ID")
			}
		})
	}
}

func TestVLLMChatCompletionLimit(t *testing.T) {
	observed := make(chan string, 1)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req struct {
			Model string          `json:"model"`
			Limit json.RawMessage `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "snapshot" {
			t.Errorf("unexpected upstream request body %+v: %v", req, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		observed <- string(req.Limit)
		io.WriteString(w, `{"model":"snapshot","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"text"}}]}`)
	}))
	defer runtime.Close()
	chat := Model{Name: "test", Provider: VLLMProvider, BaseURL: runtime.URL + "/v1", Model: "snapshot", Role: "chat", Revision: "r1"}
	cfg, err := loadModelWithField(t, chat, "max_completion_tokens", "32768")
	if err != nil {
		t.Fatal(err)
	}
	legacy := chat
	legacy.Name = "legacy"
	compatible := chat
	compatible.Name, compatible.Provider = "compatible", "openai-compatible"
	cfg.Models = append(cfg.Models, legacy, compatible)
	cfg, err = cfg.Settings(1).Apply(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w := perform(h, "GET", "/v1/models", "")
	var inventory struct {
		Data []struct {
			ID    string          `json:"id"`
			Limit json.RawMessage `json:"max_completion_tokens"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &inventory); err != nil || w.Code != http.StatusOK || len(inventory.Data) != 3 {
		t.Fatalf("model inventory: HTTP %d %s, decode error %v", w.Code, w.Body, err)
	}
	if entry := inventory.Data[0]; entry.ID != chat.ID() || string(entry.Limit) != "32768" {
		t.Errorf("limited model inventory: %s has limit %s", entry.ID, entry.Limit)
	}
	if entry := inventory.Data[1]; entry.ID != legacy.ID() || entry.Limit != nil {
		t.Errorf("legacy model inventory: %s has limit %s", entry.ID, entry.Limit)
	}
	countRequest := strings.Replace(chatRequest(chat.ID()), `"max_completion_tokens":42`, `"max_completion_tokens":24576`, 1)
	if w := perform(h, "POST", tokenCountPath, countRequest); w.Code != http.StatusNotImplemented || !strings.Contains(w.Body.String(), `"code":"TOKEN_COUNT_UNSUPPORTED"`) {
		t.Errorf("token count: HTTP %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		name, model, input, want string
	}{
		{"omitted", chat.ID(), "", "32768"},
		{"below", chat.ID(), "24576", "24576"},
		{"equal", chat.ID(), "32768", "32768"},
		{"above", chat.ID(), "65536", "32768"},
		{"legacy omitted", legacy.ID(), "", ""},
		{"legacy maximum", legacy.ID(), "16384", "16384"},
		{"compatible maximum", compatible.ID(), "16384", "16384"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := chatRequest(tc.model)
			if tc.input == "" {
				body = strings.Replace(body, `,"max_completion_tokens":42`, "", 1)
			} else {
				body = strings.Replace(body, `"max_completion_tokens":42`, `"max_completion_tokens":`+tc.input, 1)
			}
			w := perform(h, "POST", "/v1/chat/completions", body)
			if w.Code != http.StatusOK {
				t.Fatalf("completion: HTTP %d %s", w.Code, w.Body)
			}
			select {
			case got := <-observed:
				if got != tc.want {
					t.Errorf("upstream completion limit = %q, want %q", got, tc.want)
				}
			default:
				t.Error("no upstream request received")
			}
		})
	}
	for _, profile := range []Model{legacy, compatible} {
		t.Run(profile.Name+" rejects over the legacy maximum", func(t *testing.T) {
			body := strings.Replace(chatRequest(profile.ID()), `"max_completion_tokens":42`, `"max_completion_tokens":16385`, 1)
			if w := perform(h, "POST", "/v1/chat/completions", body); w.Code != http.StatusBadRequest {
				t.Errorf("request above 16384: HTTP %d %s", w.Code, w.Body)
			}
			select {
			case got := <-observed:
				t.Errorf("request above 16384 reached upstream with limit %s", got)
			default:
			}
		})
	}
}
