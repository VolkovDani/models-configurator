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

func TestVLLMDecisionRevision(t *testing.T) {
	m := Model{Name: "review", Provider: VLLMProvider, BaseURL: "http://localhost:8000/v1", Model: "d3", Role: "decision", Revision: strings.Repeat("a", 40)}
	if err := m.validate(); err != nil {
		t.Fatal(err)
	}
	other := m
	other.Revision = strings.Repeat("b", 40)
	if other.ID() == m.ID() {
		t.Fatal("snapshot change reused profile ID")
	}
	for _, revision := range []string{"main", "v1.0", "abcdef0", strings.ToUpper(m.Revision), strings.Repeat("g", 40), strings.Repeat("a", 41)} {
		other.Revision = revision
		if other.validate() == nil {
			t.Errorf("accepted revision %q", revision)
		}
	}
	m.Digest = strings.Repeat("a", 64)
	if m.validate() == nil {
		t.Fatal("accepted both types of artifact pin")
	}
}
