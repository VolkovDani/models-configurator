package manager

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// vLLM exposes the served model name and context length. The local deployment
// operator pins the artifact digest; the inventory does not report weight hashes.
func (p provider) vllmDecisionContext(ctx context.Context) (int, error) {
	var models struct {
		Object string                       `json:"object"`
		Data   []map[string]json.RawMessage `json:"data"`
	}
	var raw json.RawMessage
	if err := p.requestBounded(ctx, http.MethodGet, "/models", nil, &raw, decisionResponseLimit); err != nil {
		return 0, err
	}
	if err := uniqueDecisionJSON(raw, decisionFields{"object": nil, "data": nil}); err != nil {
		return 0, err
	}
	if err := json.Unmarshal(raw, &models); err != nil {
		return 0, err
	}
	limit := 0
	for _, m := range models.Data {
		var id string
		if err := json.Unmarshal(m["id"], &id); err != nil {
			return 0, err
		}
		if id != p.model.Model {
			continue
		}
		var object string
		var maxLen int
		if json.Unmarshal(m["object"], &object) != nil || object != "model" ||
			json.Unmarshal(m["max_model_len"], &maxLen) != nil || maxLen <= 0 || limit != 0 {
			return 0, errors.New("invalid or ambiguous vLLM model card")
		}
		limit = maxLen
	}
	if models.Object != "list" || limit == 0 {
		return 0, errors.New("vLLM decision model unavailable")
	}
	return limit, nil
}

type vllmDecisionResponse struct {
	Object  string                    `json:"object"`
	Model   string                    `json:"model"`
	Answers map[string]decisionAnswer `json:"answers"`
	Usage   decisionUsage             `json:"usage"`
}

var vllmDecisionFields = decisionFields{
	"object": nil, "model": nil, "id": nil, "created": nil, "diagnostics": nil, "joint": nil,
	"answers": {"classification": {"type": nil, "choice": nil, "confidence": nil, "probabilities": nil}},
	"usage":   {"input_tokens": nil, "output_tokens": nil},
}

func (res *vllmDecisionResponse) UnmarshalJSON(data []byte) error {
	if err := uniqueDecisionJSON(data, vllmDecisionFields); err != nil {
		return err
	}
	type response vllmDecisionResponse
	return json.Unmarshal(data, (*response)(res))
}

func (p provider) vllmDecision(ctx context.Context, in decisionRequest) (decisionReply, error) {
	out := decisionReply{Model: in.Model, Digest: in.Digest}
	if measuredDecisionProfiles[d3DecisionDigest].hasReservedToken(in) {
		out.Reason = "reserved_token"
		return out, nil
	}
	if len(in.Question.Criteria) > 255 {
		out.Reason = "input_limit"
		return out, nil
	}
	// D3 renders per-question instructions. Top-level instructions are rejected.
	body, err := json.Marshal(map[string]any{
		"model": p.model.Model, "state": in.State,
		"questions": map[string]decisionQuestion{"classification": in.Question},
	})
	if err != nil {
		return decisionReply{}, err
	}
	if len(body) > decisionRequestLimit {
		out.Reason = "input_limit"
		return out, nil
	}
	limit, err := p.vllmDecisionContext(ctx)
	if err != nil {
		return decisionReply{}, err
	}
	var res vllmDecisionResponse
	err = p.requestJSONBounded(ctx, http.MethodPost, "/systemone", body, &res, decisionResponseLimit)
	if err == upstreamStatus(http.StatusRequestEntityTooLarge) {
		out.Reason = "input_limit"
		return out, nil
	}
	if err != nil {
		return decisionReply{}, err
	}
	answer := res.Answers["classification"]
	// D3 reads the whole prompt once and generates no tokens. Its confidence
	// equals the selected option's probability, and that option is an argmax.
	if res.Object != "structured_decision" || res.Model != p.model.Model ||
		res.Usage.InputTokens == nil || *res.Usage.InputTokens <= 0 || *res.Usage.InputTokens > limit ||
		res.Usage.OutputTokens == nil || *res.Usage.OutputTokens != 0 || !answer.valid(in.Question.Criteria) {
		return decisionReply{}, errors.New("invalid vLLM D3 decision output")
	}
	if *answer.Probabilities[answer.Choice] != *answer.Confidence {
		return decisionReply{}, errors.New("inconsistent vLLM D3 confidence")
	}
	for _, score := range answer.Probabilities {
		if *score > *answer.Confidence {
			return decisionReply{}, errors.New("inconsistent vLLM D3 choice")
		}
	}
	out.Answer, out.Usage = &answer, &res.Usage
	return out, nil
}
