package manager

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ReasoningPolicy declares the controls an operator has verified on a vLLM chat
// deployment. An empty policy supports turning thinking off.
type ReasoningPolicy struct {
	MaxThinkingTokenBudget     *int `json:"max_thinking_token_budget,omitempty"`
	DefaultThinkingTokenBudget *int `json:"default_thinking_token_budget,omitempty"`
}

func (p ReasoningPolicy) validate() error {
	ceiling, fallback := p.MaxThinkingTokenBudget, p.DefaultThinkingTokenBudget
	if ceiling != nil && *ceiling < 1 {
		return errors.New("max_thinking_token_budget must be a positive integer")
	}
	if fallback == nil || *fallback == 0 {
		return nil
	}
	if *fallback < 0 || ceiling == nil || *fallback > *ceiling {
		return errors.New("default_thinking_token_budget must be zero or a positive integer within max_thinking_token_budget")
	}
	return nil
}

func (p *ReasoningPolicy) budget(requested json.RawMessage, completionLimit *int) (*int, error) {
	if requested == nil {
		if p == nil {
			return nil, nil
		}
		budget := p.DefaultThinkingTokenBudget
		if budget == nil {
			budget = p.MaxThinkingTokenBudget
		}
		if budget != nil && completionLimit != nil && *budget >= *completionLimit {
			return new(*completionLimit - 1), nil
		}
		return budget, nil
	}
	var budget *int
	if err := json.Unmarshal(requested, &budget); err != nil || budget == nil || *budget < 0 {
		return nil, errors.New("thinking_token_budget must be a non-negative integer")
	}
	if p == nil {
		return nil, errors.New("this profile does not support thinking_token_budget; omit it to use the model default")
	}
	if *budget == 0 {
		return budget, nil
	}
	if p.MaxThinkingTokenBudget == nil {
		return nil, errors.New("this profile supports disabling reasoning only; set thinking_token_budget to 0 or omit it")
	}
	if *budget > *p.MaxThinkingTokenBudget {
		return nil, fmt.Errorf("thinking_token_budget exceeds the profile ceiling of %d", *p.MaxThinkingTokenBudget)
	}
	if completionLimit != nil && *budget >= *completionLimit {
		return nil, fmt.Errorf("thinking_token_budget must be below the effective max_completion_tokens (%d) to leave room for the answer", *completionLimit)
	}
	return budget, nil
}
