package manager

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVLLMReasoningPolicy(t *testing.T) {
	chat := Model{Name: "test", Provider: VLLMProvider, BaseURL: "http://localhost:8000/v1", Model: "snapshot", Role: "chat", Revision: "r1"}
	compatible, embedding, decision := chat, chat, chat
	compatible.Provider = "openai-compatible"
	embedding.Role = "embeddings"
	decision.Role, decision.Revision = "decision", strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, policy string
		model        Model
		valid        bool
	}{
		{"legacy", "", chat, true},
		{"off capability", "{}", chat, true},
		{"off by default", `{"default_thinking_token_budget":0}`, chat, true},
		{"numeric ceiling", `{"max_thinking_token_budget":128}`, chat, true},
		{"bounded default", `{"max_thinking_token_budget":128,"default_thinking_token_budget":128}`, chat, true},
		{"positive default needs ceiling", `{"default_thinking_token_budget":1}`, chat, false},
		{"over ceiling", `{"max_thinking_token_budget":8,"default_thinking_token_budget":9}`, chat, false},
		{"zero ceiling", `{"max_thinking_token_budget":0}`, chat, false},
		{"negative default", `{"default_thinking_token_budget":-1}`, chat, false},
		{"fractional limit", `{"max_thinking_token_budget":1.2}`, chat, false},
		{"unknown property", `{"enable_thinking":true}`, chat, false},
		{"compatible", "{}", compatible, false},
		{"other role", "{}", embedding, false},
		{"decision", "{}", decision, false},
		{"ollama", "{}", fixture("http://localhost:11434", "chat"), false},
		{"npu", "{}", npuModel("unix:///run/models-npu/runtime.sock"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadModelWithField(t, tc.model, "reasoning", tc.policy)
			if !tc.valid {
				if err == nil {
					t.Fatal("accepted invalid reasoning policy")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err = cfg.Settings(1).Apply(cfg)
			if err != nil {
				t.Fatal(err)
			}
			h := mustNew(t, cfg.Models[0])
			w := perform(h, "GET", "/v1/models", "")
			var inventory struct {
				Data []struct {
					ID        string         `json:"id"`
					Reasoning map[string]int `json:"reasoning"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &inventory); err != nil || len(inventory.Data) != 1 {
				t.Fatalf("inventory: %s (%v)", w.Body, err)
			}
			var want map[string]int
			if tc.policy != "" {
				if err := json.Unmarshal([]byte(tc.policy), &want); err != nil {
					t.Fatal(err)
				}
			}
			if got := inventory.Data[0]; got.ID != tc.model.ID() || (got.Reasoning == nil) != (want == nil) || !maps.Equal(got.Reasoning, want) {
				t.Errorf("inventory: profile %s policy %v, want %s %s", got.ID, got.Reasoning, tc.model.ID(), tc.policy)
			}
		})
	}
}

func TestVLLMReasoningRequests(t *testing.T) {
	const ceiling = `{"max_thinking_token_budget":128}`
	const bounded = `{"max_thinking_token_budget":128,"default_thinking_token_budget":32}`
	const off = `{"max_thinking_token_budget":128,"default_thinking_token_budget":0}`
	const disabled = `{"enable_thinking":false}`
	const enabled = `{"enable_thinking":true}`
	for _, tc := range []struct {
		name, policy, budget, total string
		profileTotal                int
		kwargs, forwarded, invalid  string
	}{
		{"unchanged profile", "", "", "", 0, "", "", ""},
		{"template default", "{}", "", "", 0, "", "", ""},
		{"disable", "{}", "0", "16", 0, disabled, "", ""},
		{"inherit disabled", off, "", "16", 0, disabled, "", ""},
		{"inherit numeric", bounded, "", "1024", 0, enabled, "32", ""},
		{"inherit ceiling", ceiling, "", "", 0, enabled, "128", ""},
		{"leave visible room", bounded, "", "32", 0, enabled, "31", ""},
		{"one visible token", bounded, "", "1", 0, disabled, "", ""},
		{"explicit numeric", bounded, "8", "16", 0, enabled, "8", ""},
		{"explicit ceiling", bounded, "128", "1024", 0, enabled, "128", ""},
		{"unsupported off", "", "0", "16", 0, "", "", "profile"},
		{"unsupported positive", "{}", "1", "16", 0, "", "", "support"},
		{"above ceiling", bounded, "129", "1024", 0, "", "", "128"},
		{"no room", bounded, "16", "16", 0, "", "", "max_completion_tokens"},
		{"profile total ceiling", bounded, "32", "1024", 32, "", "", "max_completion_tokens"},
		{"inherited profile total ceiling", ceiling, "", "1024", 32, enabled, "31", ""},
		{"negative", bounded, "-1", "16", 0, "", "", "thinking_token_budget"},
		{"fraction", bounded, "1.5", "16", 0, "", "", "integer"},
		{"null", bounded, "null", "16", 0, "", "", "integer"},
		{"string", bounded, `"1"`, "16", 0, "", "", "integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := make(chan map[string]json.RawMessage, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				wire <- payload
				io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
			}))
			defer upstream.Close()
			chat := Model{Name: "test", Provider: VLLMProvider, BaseURL: upstream.URL + "/v1", Model: "snapshot", Role: "chat", Revision: "r1"}
			wantTotal := tc.total
			if tc.profileTotal > 0 {
				chat.MaxCompletionTokens = &tc.profileTotal
				wantTotal = fmt.Sprint(tc.profileTotal)
			}
			cfg, err := loadModelWithField(t, chat, "reasoning", tc.policy)
			if err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]`, chat.ID())
			if tc.budget != "" {
				body += `,"thinking_token_budget":` + tc.budget
			}
			if tc.total != "" {
				body += `,"max_completion_tokens":` + tc.total
			}
			w := perform(mustNew(t, cfg.Models[0]), "POST", "/v1/chat/completions", body+"}")
			if tc.invalid != "" {
				if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.invalid) {
					t.Errorf("invalid request: HTTP %d %s, want 400 with %q", w.Code, w.Body, tc.invalid)
				}
				if len(wire) != 0 {
					t.Fatal("invalid request reached upstream")
				}
				return
			}
			if w.Code != http.StatusOK || len(wire) != 1 {
				t.Fatalf("completion: HTTP %d %s", w.Code, w.Body)
			}
			got := <-wire
			if string(got["chat_template_kwargs"]) != tc.kwargs || string(got["thinking_token_budget"]) != tc.forwarded || string(got["max_completion_tokens"]) != wantTotal {
				t.Errorf("wire payload %s, want kwargs %q, thinking %q, completion %q", got, tc.kwargs, tc.forwarded, wantTotal)
			}
		})
	}
}
