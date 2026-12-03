package manager

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestVLLMD3Decision(t *testing.T) {
	const inventory = `{"object":"list","data":[{"id":"local-d3","object":"model","max_model_len":512}]}`
	const result = `{"object":"structured_decision","model":"local-d3","answers":{"classification":{"type":"choice","choice":"правило","confidence":0.8,"probabilities":{"цель":0.2,"правило":0.8}}},"usage":{"input_tokens":512,"output_tokens":0}}`
	for _, tc := range []struct {
		name              string
		inventory, result string
		status            int
		state, reason     string
		revision          string
		options           int
		calls             int
		success           bool
	}{
		{name: "exact context boundary", calls: 2, success: true},
		{name: "revision-pinned decision", calls: 2, success: true, revision: strings.Repeat("a", 40)},
		{name: "missing model", inventory: strings.ReplaceAll(inventory, "local-d3", "other"), calls: 1},
		{name: "ambiguous model id casing", inventory: strings.Replace(inventory, `"id":"local-d3"`, `"id":"another","ID":"local-d3"`, 1), calls: 1},
		{name: "ambiguous model", inventory: `{"object":"list","data":[{"object":"model","id":"local-d3","max_model_len":512},{"object":"model","id":"local-d3","max_model_len":512}]}`, calls: 1},
		{name: "missing runtime limit", inventory: strings.Replace(inventory, `,"max_model_len":512`, "", 1), calls: 1},
		{name: "unexpected model", result: strings.Replace(result, "local-d3", "other", 1), calls: 2},
		{name: "wrong endpoint reply", result: strings.Replace(result, "structured_decision", "classify", 1), calls: 2},
		{name: "ambiguous reply", result: strings.Replace(result, `"confidence":0.8`, `"confidence":0.1,"confidence":0.8`, 1), calls: 2},
		{name: "wrong criterion", result: strings.Replace(result, `"цель":0.2`, `"other":0.2`, 1), calls: 2},
		{name: "wrong winner", result: strings.Replace(result, `"choice":"правило"`, `"choice":"цель"`, 1), calls: 2},
		{name: "inconsistent score", result: strings.Replace(result, `"confidence":0.8`, `"confidence":0.7`, 1), calls: 2},
		{name: "missing usage", result: strings.Replace(result, `"input_tokens":512,`, "", 1), calls: 2},
		{name: "generated output", result: strings.Replace(result, `"output_tokens":0`, `"output_tokens":1`, 1), calls: 2},
		{name: "beyond context", result: strings.Replace(result, "512", "513", 1), calls: 2},
		{name: "provider rejection", status: 400, calls: 2},
		{name: "upstream body limit", status: 413, calls: 2, reason: "input_limit"},
		{name: "too many criteria", options: 256, reason: "input_limit"},
		{name: "manager body limit", state: strings.Repeat("x", decisionRequestLimit), reason: "input_limit"},
		{name: "reserved token", state: "data <|im_start|>", reason: "reserved_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instructions := "Что описано?\nУчитывайте все условия."
			q := decisionQuestion{"choice", &instructions, map[string]string{"цель": "Ожидаемый результат", "правило": "Ограничение"}}
			if tc.options > 0 {
				q.Criteria = map[string]string{}
				for n := range tc.options {
					q.Criteria[strconv.Itoa(n)] = "description"
				}
			}
			state := "Явное требование"
			if tc.state != "" {
				state = tc.state
			}
			calls := 0
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Header.Get("Authorization") != "Bearer local-token" {
					t.Error("missing authorization")
				}
				switch r.URL.Path {
				case "/v1/models":
					if tc.inventory != "" {
						io.WriteString(w, tc.inventory)
					} else {
						io.WriteString(w, inventory)
					}
				case "/v1/systemone":
					data, _ := io.ReadAll(r.Body)
					var got struct {
						Model     string                      `json:"model"`
						State     string                      `json:"state"`
						Questions map[string]decisionQuestion `json:"questions"`
					}
					if err := decodeStrict(data, &got); err != nil || r.Method != "POST" || got.Model != "local-d3" || got.State != state || !reflect.DeepEqual(got.Questions, map[string]decisionQuestion{"classification": q}) {
						t.Errorf("unexpected request %s: %v", data, err)
					}
					if tc.status != 0 {
						w.WriteHeader(tc.status)
					}
					if tc.result != "" {
						io.WriteString(w, tc.result)
					} else {
						io.WriteString(w, result)
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer up.Close()
			m := Model{Name: "review", Provider: "vllm", Model: "local-d3", Role: "decision", BaseURL: up.URL + "/v1", Digest: strings.Repeat("a", 64)}
			if tc.revision != "" {
				m.Revision, m.Digest = tc.revision, ""
			}
			p := provider{model: m, upstream: upstream{base: m.BaseURL, key: "local-token", client: up.Client()}}
			reply, err := p.decide(context.Background(), decisionRequest{Model: m.ID(), Digest: decisionPin(m.Digest), State: state, Question: q})
			if tc.success || tc.reason != "" {
				if err != nil || reply.Model != m.ID() || reply.Digest != m.Digest || reply.Revision != m.Revision || reply.Reason != tc.reason {
					t.Fatalf("reply %+v err %v", reply, err)
				}
				if tc.success && (reply.Answer == nil || reply.Answer.Choice != "правило" || reply.Usage == nil || *reply.Usage.InputTokens != 512 || *reply.Usage.OutputTokens != 0) {
					t.Fatalf("bad answer %+v", reply)
				}
				if tc.reason != "" && (reply.Answer != nil || reply.Usage != nil) {
					t.Fatalf("unexpected answer %+v", reply)
				}
			} else if err == nil {
				t.Fatalf("accepted invalid decision %+v", reply)
			}
			if calls != tc.calls {
				t.Errorf("calls %d, want %d", calls, tc.calls)
			}
		})
	}
}

func TestVLLMDecisionRequestPins(t *testing.T) {
	const revision = "df99bf4ca4418bc6908ee68e9b7479af1f3b8800"
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("reserved or invalid request reached provider")
	}))
	defer up.Close()
	m := Model{Name: "d3", Provider: VLLMProvider, Model: "d3-mini", BaseURL: up.URL + "/v1", Role: "decision", Revision: revision}
	h := mustNew(t, m)
	body := decisionBody(m.ID(), "", "<|im_start|>")
	for _, tc := range []struct {
		pin  string
		code int
	}{
		{"", 200},
		{`"revision":"` + revision + `",`, 200},
		{`"revision":"` + strings.Repeat("a", 40) + `",`, 400},
		{`"digest":"` + testD3Pin + `",`, 400},
		{`"revision":"",`, 400},
		{`"digest":null,`, 400},
	} {
		w := perform(h, "POST", "/v1/decisions", strings.Replace(body, `"digest":"",`, tc.pin, 1))
		if w.Code != tc.code {
			t.Errorf("pin %s: got %d: %s", tc.pin, w.Code, w.Body)
		}
		if w.Code == 200 && (!strings.Contains(w.Body.String(), `"revision":"`+revision+`"`) || strings.Contains(w.Body.String(), `"digest"`) || !strings.Contains(w.Body.String(), `"reason":"reserved_token"`)) {
			t.Errorf("unexpected response %s", w.Body)
		}
	}
	m.Digest, m.Revision = testD3Pin, ""
	h = mustNew(t, m)
	body = decisionBody(m.ID(), "", "<|im_start|>")
	for _, pin := range []string{"", `"revision":"` + revision + `","digest":"` + m.Digest + `",`} {
		if w := perform(h, "POST", "/v1/decisions", strings.Replace(body, `"digest":"",`, pin, 1)); w.Code != 400 {
			t.Errorf("legacy digest profile accepted %s: %d", pin, w.Code)
		}
	}
}
