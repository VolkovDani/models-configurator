package manager

import (
	"strings"
	"testing"
)

func TestVLLMDecisionConfig(t *testing.T) {
	m := Model{Name: "review", Provider: "vllm", BaseURL: "http://inference.internal:8002/v1", Model: "d3-mini", Digest: strings.Repeat("3", 64), Role: "decision", KeyEnv: "D3_TOKEN"}
	if err := m.validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Model){
		func(m *Model) { m.Digest = "" },
		func(m *Model) { m.Digest = "latest" },
		func(m *Model) { m.BaseURL = "http://inference.internal:8002" },
		func(m *Model) { m.BaseURL = "file:///v1" },
		func(m *Model) { m.KeyEnv = "bad variable" },
		func(m *Model) { m.Revision = "other" },
	} {
		invalid := m
		change(&invalid)
		if invalid.validate() == nil {
			t.Errorf("accepted invalid decision profile: %+v", invalid)
		}
	}
}
