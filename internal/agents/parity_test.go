package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
)

var agentsParityDir = filepath.Join("..", "..", "testdata", "parity", "agents")

// agentsParityNow is the fixed clock scripts/parity.mjs gives providerResetAt.
var agentsParityNow = time.Date(2026, time.December, 5, 16, 0, 0, 0, time.UTC)

// parityCase is one entry of testdata/parity/agents/cases.json. Each section
// uses only some of the fields.
type parityCase struct {
	Name string `json:"name"`

	// claudeArgs, codexArgs: a raw agent for AgentSchema, or a whole config
	// for ConfigSchema whose reviewer is used.
	Agent      any    `json:"agent"`
	Config     any    `json:"config"`
	SchemaPath string `json:"schemaPath"`
	Extras     *struct {
		SystemPromptFile string          `json:"systemPromptFile"`
		JSONSchema       json.RawMessage `json:"jsonSchema"`
		SettingsFile     string          `json:"settingsFile"`
		MaxBudgetUsd     *float64        `json:"maxBudgetUsd"`
	} `json:"extras"`

	// quoteForCmd, formatBudget, denySettings
	// A string for quoteForCmd, the codexOutcome input object otherwise.
	Input    json.RawMessage `json:"input"`
	Usd      float64         `json:"usd"`
	Commands *[]string       `json:"commands"`

	// claudeTranscripts, codexUsage, codexMessageFromJsonl
	Transcript string                  `json:"transcript"`
	Pricing    map[string]config.Price `json:"pricing"`

	// toolEventsFromLine
	Line string `json:"line"`

	// codexOutcome
	OutcomeInput *struct {
		AnswerFile *string `json:"answerFile"`
		Stdout     string  `json:"stdout"`
		Code       *int    `json:"code"`
		TimedOut   bool    `json:"timedOut"`
		TimeoutMs  int     `json:"timeoutMs"`
		Stderr     string  `json:"stderr"`
		BudgetKill *struct {
			EstimateUsd float64 `json:"estimateUsd"`
			BudgetUsd   float64 `json:"budgetUsd"`
		} `json:"budgetKill"`
	} `json:"-"`

	// classifyProviderFailure, codexProviderFailure, providerResetAt,
	// describeAbort
	Messages []any  `json:"messages"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	Message  string `json:"message"`
	Subtype  string `json:"subtype"`
}

// parityAgent parses a case's agent as scripts/parity.mjs does.
func parityAgent(t *testing.T, c parityCase) config.Agent {
	t.Helper()
	if c.Config != nil {
		cfg, issues := config.Parse(c.Config)
		if len(issues) > 0 || cfg.Agents.Reviewer == nil {
			t.Fatalf("config does not parse to a reviewer: %v", issues)
		}
		return *cfg.Agents.Reviewer
	}
	agent, issues := config.ParseAgent(c.Agent)
	if len(issues) > 0 {
		t.Fatalf("agent does not parse: %v", issues)
	}
	return agent
}

func parityTranscript(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(agentsParityDir, "transcripts", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// orNull is the script's `value ?? null` for Go's zero-valued absents.
func orNull[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

func claudeResultJSON(r ClaudeResult) map[string]any {
	m := map[string]any{
		"text":            r.Text,
		"costUsd":         r.CostUsd,
		"sessionId":       orNull(r.SessionID),
		"subtype":         r.Subtype,
		"aborted":         r.Aborted,
		"providerFailure": nil,
		"budgetExceeded":  orNull(r.BudgetExceeded),
	}
	if r.ProviderFailure != nil {
		m["providerFailure"] = r.ProviderFailure
	}
	return m
}

// agentsParityRun computes one case's result fields, the golden entry minus
// its name.
var agentsParityRun = map[string]func(t *testing.T, c parityCase) map[string]any{
	"claudeArgs": func(t *testing.T, c parityCase) map[string]any {
		var extras ClaudeArgExtras
		if e := c.Extras; e != nil {
			extras = ClaudeArgExtras{SystemPromptFile: e.SystemPromptFile, SettingsFile: e.SettingsFile, MaxBudgetUsd: e.MaxBudgetUsd}
			if len(e.JSONSchema) > 0 {
				extras.JSONSchema = e.JSONSchema
			}
		}
		args := ClaudeArgs(parityAgent(t, c), extras)
		quoted := make([]string, len(args))
		for i, arg := range args {
			quoted[i] = QuoteForCmd(arg)
		}
		return map[string]any{"args": args, "quoted": quoted}
	},
	"codexArgs": func(t *testing.T, c parityCase) map[string]any {
		return map[string]any{"args": CodexArgs(parityAgent(t, c), c.SchemaPath)}
	},
	"quoteForCmd": func(t *testing.T, c parityCase) map[string]any {
		var input string
		if err := json.Unmarshal(c.Input, &input); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"input": input, "output": QuoteForCmd(input)}
	},
	"formatBudget": func(t *testing.T, c parityCase) map[string]any {
		return map[string]any{"usd": c.Usd, "output": FormatBudget(c.Usd)}
	},
	"denySettings": func(t *testing.T, c parityCase) map[string]any {
		commands := config.DefaultDenyCommands
		if c.Commands != nil {
			commands = *c.Commands
		}
		return map[string]any{"settings": DenySettings(commands)}
	},
	"claudeTranscripts": func(t *testing.T, c parityCase) map[string]any {
		stdout := parityTranscript(t, c.Transcript)
		return map[string]any{
			"stream": claudeResultJSON(ParseClaudeStream(stdout)),
			"result": claudeResultJSON(ParseClaudeResult(stdout)),
		}
	},
	// The golden leaves out `at`, which reads the clock.
	"toolEventsFromLine": func(t *testing.T, c parityCase) map[string]any {
		events := []any{}
		for _, e := range ToolEventsFromLine(c.Line) {
			var detail any
			if e.Detail != nil {
				detail = *e.Detail
			}
			events = append(events, map[string]any{"name": e.Name, "detail": detail})
		}
		return map[string]any{"events": events}
	},
	"codexUsage": func(t *testing.T, c parityCase) map[string]any {
		var who struct {
			Provider string  `json:"provider"`
			Model    *string `json:"model"`
		}
		raw, _ := json.Marshal(c.Agent)
		if err := json.Unmarshal(raw, &who); err != nil {
			t.Fatal(err)
		}
		var usage CodexUsage
		for _, line := range strings.Split(parityTranscript(t, c.Transcript), "\n") {
			usage.Add(line)
		}
		total := usage.Total()
		out := map[string]any{"seen": usage.Seen(), "total": total, "price": nil, "costUsd": nil}
		if price, ok := PriceFor(config.Agent{Provider: who.Provider, Model: who.Model}, c.Pricing); ok {
			out["price"] = price
			out["costUsd"] = EstimateCostUsd(total, price)
		}
		return out
	},
	"codexMessageFromJsonl": func(t *testing.T, c parityCase) map[string]any {
		var message any
		if text, ok := CodexMessageFromJsonl(parityTranscript(t, c.Transcript)); ok {
			message = text
		}
		return map[string]any{"message": message}
	},
	"codexOutcome": func(t *testing.T, c parityCase) map[string]any {
		in := c.OutcomeInput
		if in == nil {
			t.Fatal("codexOutcome case has no input")
		}
		var kill *BudgetKill
		if in.BudgetKill != nil {
			kill = &BudgetKill{EstimateUsd: in.BudgetKill.EstimateUsd, BudgetUsd: in.BudgetKill.BudgetUsd}
		}
		r := CodexOutcome(CodexOutcomeInput{
			AnswerFile: in.AnswerFile,
			Stdout:     in.Stdout,
			Code:       in.Code,
			TimedOut:   in.TimedOut,
			TimeoutMs:  in.TimeoutMs,
			Stderr:     in.Stderr,
			BudgetKill: kill,
		})
		return map[string]any{"result": map[string]any{
			"text":           r.Text,
			"ok":             r.OK,
			"lingered":       r.Lingered,
			"budgetExceeded": orNull(r.BudgetExceeded),
			"note":           orNull(r.Note),
			"error":          orNull(r.Error),
		}}
	},
	"classifyProviderFailure": func(t *testing.T, c parityCase) map[string]any {
		var failure any
		if f := ClassifyProviderFailure(c.Messages...); f != nil {
			failure = f
		}
		return map[string]any{"failure": failure}
	},
	"codexProviderFailure": func(t *testing.T, c parityCase) map[string]any {
		var failure any
		if f := CodexProviderFailure(c.Stdout, c.Stderr); f != nil {
			failure = f
		}
		return map[string]any{"failure": failure}
	},
	"providerResetAt": func(t *testing.T, c parityCase) map[string]any {
		var at any
		if reset, ok := ProviderResetAt(c.Message, agentsParityNow); ok {
			at = reset.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		return map[string]any{"message": c.Message, "resetAt": at}
	},
	"describeAbort": func(t *testing.T, c parityCase) map[string]any {
		return map[string]any{"subtype": c.Subtype, "text": DescribeAbort(c.Subtype)}
	},
}

// decodeJSON round-trips v through json.Marshal so it compares with a
// decoded golden value.
func decodeJSON(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readParityJSON(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(agentsParityDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestAgentsParity(t *testing.T) {
	var cases map[string][]json.RawMessage
	readParityJSON(t, "cases.json", &cases)
	var golden map[string][]map[string]any
	readParityJSON(t, "expected.json", &golden)

	sections := make([]string, 0, len(agentsParityRun))
	for section := range agentsParityRun {
		sections = append(sections, section)
	}
	sort.Strings(sections)
	for section := range cases {
		if _, ok := agentsParityRun[section]; !ok {
			t.Errorf("cases.json has a section %q the Go test does not run", section)
		}
	}
	for section := range golden {
		if _, ok := agentsParityRun[section]; !ok {
			t.Errorf("expected.json has a section %q the Go test does not run", section)
		}
	}

	for _, section := range sections {
		t.Run(section, func(t *testing.T) {
			want := map[string]map[string]any{}
			for _, entry := range golden[section] {
				name, _ := entry["name"].(string)
				want[name] = entry
			}
			if len(want) != len(cases[section]) {
				t.Errorf("expected.json has %d %s entries, cases.json %d", len(want), section, len(cases[section]))
			}
			for _, raw := range cases[section] {
				var c parityCase
				if err := json.Unmarshal(raw, &c); err != nil {
					t.Fatal(err)
				}
				if section == "codexOutcome" {
					if err := json.Unmarshal(c.Input, &c.OutcomeInput); err != nil {
						t.Fatal(err)
					}
				}
				t.Run(c.Name, func(t *testing.T) {
					w, ok := want[c.Name]
					if !ok {
						t.Fatalf("expected.json has no %s entry %q", section, c.Name)
					}
					got := agentsParityRun[section](t, c)
					got["name"] = c.Name
					g := decodeJSON(t, got)
					if !reflect.DeepEqual(g, decodeJSON(t, w)) {
						gj, _ := json.Marshal(g)
						wj, _ := json.Marshal(w)
						t.Errorf("\n got: %s\nwant: %s", gj, wj)
					}
				})
			}
		})
	}
}
