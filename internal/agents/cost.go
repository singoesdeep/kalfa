package agents

import (
	"encoding/json"
	"math"
	"strconv"

	"github.com/singoesdeep/kalfa/internal/config"
)

// TokenUsage is token counts as codex reports them. Input includes
// CachedInput.
type TokenUsage struct {
	Input       float64 `json:"input"`
	CachedInput float64 `json:"cachedInput"`
	Output      float64 `json:"output"`
}

// tokenCount is num: a finite JSON number, else 0. parseJSON keeps numbers
// as json.Number, so one JSON.parse reads as Infinity (1e999) is 0 here too.
func tokenCount(v any) float64 {
	n, ok := v.(json.Number)
	if !ok {
		return 0
	}
	f, _ := strconv.ParseFloat(string(n), 64)
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return 0
	}
	return f
}

// usageFrom is usageFrom: an object holding input_tokens or output_tokens
// (with any value, null included) is a usage; anything else is not.
func usageFrom(raw any) (TokenUsage, bool) {
	u, ok := raw.(map[string]any)
	if !ok {
		return TokenUsage{}, false
	}
	_, hasInput := u["input_tokens"]
	_, hasOutput := u["output_tokens"]
	if !hasInput && !hasOutput {
		return TokenUsage{}, false
	}
	return TokenUsage{
		Input:       tokenCount(u["input_tokens"]),
		CachedInput: tokenCount(u["cached_input_tokens"]),
		// reasoning_output_tokens is a breakdown of output_tokens, so it is
		// not added a second time.
		Output: tokenCount(u["output_tokens"]),
	}, true
}

// CodexUsage is the running token total from a `codex exec --json` event
// stream (CodexUsage in src/agents/provider.ts). The zero value is ready.
//
//   - {"type":"turn.completed","usage":{...}}: per turn, summed.
//   - info.total_token_usage under the event, msg or payload: older
//     token_count events, already cumulative, so the latest one wins.
//
// Anything else, including a line that is not a JSON object, is ignored.
type CodexUsage struct {
	turns      TokenUsage
	cumulative *TokenUsage
	seen       bool
}

// Add reads one line of the event stream.
func (c *CodexUsage) Add(line string) {
	parsed, ok := parseJSON(line)
	if !ok {
		return
	}
	event, ok := parsed.(map[string]any)
	if !ok {
		return
	}

	if t, isString := event["type"].(string); isString && t == "turn.completed" {
		if usage, ok := usageFrom(event["usage"]); ok {
			c.turns = TokenUsage{
				Input:       c.turns.Input + usage.Input,
				CachedInput: c.turns.CachedInput + usage.CachedInput,
				Output:      c.turns.Output + usage.Output,
			}
			c.seen = true
		}
		return
	}

	for _, holder := range []any{event, event["msg"], event["payload"]} {
		h, ok := holder.(map[string]any)
		if !ok {
			continue
		}
		info, ok := h["info"].(map[string]any)
		if !ok {
			continue
		}
		if usage, ok := usageFrom(info["total_token_usage"]); ok {
			c.cumulative = &usage
			c.seen = true
			return
		}
	}
}

// Seen reports whether any usage at all has been seen.
func (c *CodexUsage) Seen() bool { return c.seen }

// Total is the larger of the two accountings, so neither format can
// under-count the other.
func (c *CodexUsage) Total() TokenUsage {
	if c.cumulative == nil {
		return c.turns
	}
	cum := *c.cumulative
	return TokenUsage{
		Input:       math.Max(cum.Input, c.turns.Input),
		CachedInput: math.Max(cum.CachedInput, c.turns.CachedInput),
		Output:      math.Max(cum.Output, c.turns.Output),
	}
}

// PriceFor is priceFor: the price row for an agent, keyed by its model, or
// by its provider when no model is set (`agent.model ?? agent.provider`).
// The user's table is consulted before config.DefaultPricing. A model
// nobody listed has no price, even when its provider has one.
//
// TODO(port): ADR 0175. The TypeScript lookup reaches Object.prototype, so
// a model named constructor, toString or __proto__ gets a non-price and a
// NaN cost there. Here it has no price.
func PriceFor(agent config.Agent, pricing map[string]config.Price) (config.Price, bool) {
	key := agent.Provider
	if agent.Model != nil {
		key = *agent.Model
	}
	if price, ok := pricing[key]; ok {
		return price, true
	}
	price, ok := config.DefaultPricing[key]
	return price, ok
}

// EstimateCostUsd is estimateCostUsd: dollars from tokens and a
// per-million price row. Cached input is priced at the cached rate, or at
// the input rate when the row has none. Each product is rounded on its own
// (float64(...)) so no platform fuses it into an FMA, keeping the result
// bit-identical to JavaScript's.
func EstimateCostUsd(usage TokenUsage, price config.Price) float64 {
	cached := math.Min(usage.CachedInput, usage.Input)
	cachedRate := price.InputPerMtok
	if price.CachedInputPerMtok != nil {
		cachedRate = *price.CachedInputPerMtok
	}
	fresh := float64((usage.Input - cached) * price.InputPerMtok)
	reused := float64(cached * cachedRate)
	out := float64(usage.Output * price.OutputPerMtok)
	return (fresh + reused + out) / 1_000_000
}
