package agents

import (
	"encoding/json"
	"math"
	"slices"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/validation"
)

func turnLine(input, cached, output float64) string {
	text, _ := json.Marshal(map[string]any{
		"type": "turn.completed",
		"usage": map[string]any{
			"input_tokens": input, "cached_input_tokens": cached, "output_tokens": output, "reasoning_output_tokens": 7,
		},
	})
	return string(text)
}

// toBeCloseTo(want, 10): |got - want| < 10^-10 / 2.
func closeTo(got, want float64) bool { return math.Abs(got-want) < 5e-11 }

// tests/codex-cost.test.ts, describe('CodexUsage').
func TestCodexUsage(t *testing.T) {
	t.Run("sums turn.completed usage across turns", func(t *testing.T) {
		var usage CodexUsage
		usage.Add(`{"type":"thread.started","thread_id":"t"}`)
		usage.Add(turnLine(1000, 200, 50))
		usage.Add(turnLine(500, 100, 25))
		if !usage.Seen() {
			t.Error("not seen")
		}
		// reasoning_output_tokens is a breakdown of output_tokens, not an extra
		if got := usage.Total(); got != (TokenUsage{Input: 1500, CachedInput: 300, Output: 75}) {
			t.Errorf("total %+v", got)
		}
	})

	t.Run("reads the older cumulative token_count shape", func(t *testing.T) {
		var usage CodexUsage
		usage.Add(`{"msg":{"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"output_tokens":2}}}}`)
		usage.Add(`{"msg":{"type":"token_count","info":{"total_token_usage":{"input_tokens":30,"output_tokens":4}}}}`)
		if got := usage.Total(); got != (TokenUsage{Input: 30, CachedInput: 0, Output: 4}) {
			t.Errorf("total %+v", got)
		}
	})

	t.Run("ignores noise without losing what it has", func(t *testing.T) {
		var usage CodexUsage
		for _, line := range []string{"not json", "42", "null", `{"type":"turn.completed"}`, `{"type":"item.completed","item":{}}`} {
			usage.Add(line)
		}
		if usage.Seen() {
			t.Error("seen")
		}
		usage.Add(turnLine(1, 0, 1))
		usage.Add("garbage")
		if got := usage.Total(); got != (TokenUsage{Input: 1, CachedInput: 0, Output: 1}) {
			t.Errorf("total %+v", got)
		}
	})
}

// Values pinned from the TypeScript with `npx tsx`.
func TestCodexUsagePinned(t *testing.T) {
	t.Run("counts a non-finite or non-number token value as 0 and a null-valued usage as usage", func(t *testing.T) {
		var usage CodexUsage
		usage.Add(`{"type":"turn.completed","usage":{"input_tokens":1e999,"cached_input_tokens":"5","output_tokens":3}}`)
		usage.Add(`{"payload":{"info":{"total_token_usage":{"output_tokens":null}}}}`)
		if !usage.Seen() {
			t.Error("not seen")
		}
		if got := usage.Total(); got != (TokenUsage{Input: 0, CachedInput: 0, Output: 3}) {
			t.Errorf("total %+v", got)
		}
	})

	t.Run("takes the latest cumulative usage, and never reads one from a turn.completed event", func(t *testing.T) {
		var usage CodexUsage
		usage.Add(`{"type":"turn.completed","info":{"total_token_usage":{"input_tokens":99}}}`)
		if usage.Seen() {
			t.Error("seen")
		}
		usage.Add(`{"info":{"total_token_usage":{"input_tokens":50,"output_tokens":5}}}`)
		usage.Add(`{"payload":{"info":{"total_token_usage":{"input_tokens":20,"cached_input_tokens":4}}}}`)
		if got := usage.Total(); got != (TokenUsage{Input: 20, CachedInput: 4, Output: 0}) {
			t.Errorf("total %+v", got)
		}
		usage.Add(`{"info":{"total_token_usage":{"cached_input_tokens":40}}}`)
		if got := usage.Total(); got != (TokenUsage{Input: 20, CachedInput: 4, Output: 0}) {
			t.Errorf("a usage without input or output tokens counted: %+v", got)
		}
	})
}

// tests/codex-cost.test.ts, describe('estimating cost').
func TestEstimatingCost(t *testing.T) {
	price := config.Price{InputPerMtok: 2, CachedInputPerMtok: ptrTo(0.5), OutputPerMtok: 8}

	t.Run("prices cached input at its own rate and the rest at the input rate", func(t *testing.T) {
		// 1M input of which 400k cached, 100k output: 0.6*2 + 0.4*0.5 + 0.1*8
		if got := EstimateCostUsd(TokenUsage{Input: 1_000_000, CachedInput: 400_000, Output: 100_000}, price); !closeTo(got, 2.2) {
			t.Errorf("got %v", got)
		}
	})

	t.Run("falls back to the input rate when no cached rate is given", func(t *testing.T) {
		got := EstimateCostUsd(TokenUsage{Input: 1_000_000, CachedInput: 1_000_000, Output: 0}, config.Price{InputPerMtok: 2, OutputPerMtok: 8})
		if !closeTo(got, 2) {
			t.Errorf("got %v", got)
		}
	})

	t.Run("looks the price up by model, then by provider when no model is set", func(t *testing.T) {
		user := map[string]config.Price{"my-model": price}
		if got, ok := PriceFor(config.Agent{Provider: "codex", Model: ptrTo("my-model")}, user); !ok || !priceEqual(got, price) {
			t.Errorf("my-model: %+v %v", got, ok)
		}
		if got, ok := PriceFor(config.Agent{Provider: "codex"}, map[string]config.Price{}); !ok || !priceEqual(got, config.DefaultPricing["codex"]) {
			t.Errorf("codex default: %+v %v", got, ok)
		}
		if got, ok := PriceFor(config.Agent{Provider: "codex"}, map[string]config.Price{"codex": price}); !ok || !priceEqual(got, price) {
			t.Errorf("codex user: %+v %v", got, ok)
		}
	})

	// Pricing a model nobody listed at the default model's rate would be a
	// confident wrong number. Unknown is the honest answer.
	t.Run("has no price for an unlisted model rather than borrowing one", func(t *testing.T) {
		if got, ok := PriceFor(config.Agent{Provider: "codex", Model: ptrTo("something-new")}, map[string]config.Price{}); ok {
			t.Errorf("got %+v", got)
		}
	})
}

func priceEqual(a, b config.Price) bool {
	if a.InputPerMtok != b.InputPerMtok || a.OutputPerMtok != b.OutputPerMtok {
		return false
	}
	if (a.CachedInputPerMtok == nil) != (b.CachedInputPerMtok == nil) {
		return false
	}
	return a.CachedInputPerMtok == nil || *a.CachedInputPerMtok == *b.CachedInputPerMtok
}

// Values pinned from the TypeScript with `npx tsx`.
func TestEstimatingCostPinned(t *testing.T) {
	t.Run("matches the JavaScript result to the last bit", func(t *testing.T) {
		got := EstimateCostUsd(TokenUsage{Input: 123457, CachedInput: 4567, Output: 8911}, config.DefaultPricing["codex"])
		if s := validation.FormatNumber(got); s != "0.238293375" {
			t.Errorf("got %s", s)
		}
	})

	t.Run("keys an empty model on itself, not on the provider", func(t *testing.T) {
		if got, ok := PriceFor(config.Agent{Provider: "codex", Model: ptrTo("")}, nil); ok {
			t.Errorf("got %+v", got)
		}
	})

	// ADR 0175: the TypeScript returns Object.prototype members here (and a
	// NaN cost); the Go maps have no prototype.
	t.Run("has no price for a model named after an Object.prototype member", func(t *testing.T) {
		for _, model := range []string{"constructor", "__proto__", "toString"} {
			if got, ok := PriceFor(config.Agent{Provider: "codex", Model: ptrTo(model)}, map[string]config.Price{}); ok {
				t.Errorf("%s: got %+v", model, got)
			}
		}
	})
}

// tests/codex-cost.test.ts, describe('codex exec --json'). Its other it,
// 'can recover the final message from the event log when no answer file
// exists', tests codexMessageFromJsonl. That it, describe('codexOutcome:
// killed for cost') and describe('AgentInvoker: a codex run over its budget
// is killed') belong to the invoker task, which ports the codex invocation
// (codexMessageFromJsonl, codexOutcome and AgentInvoker).
func TestCodexExecJSON(t *testing.T) {
	t.Run("asks for JSONL events", func(t *testing.T) {
		if args := CodexArgs(mustAgent(t, map[string]any{"provider": "codex"}), ""); !slices.Contains(args, "--json") {
			t.Errorf("args %q", args)
		}
	})
}
