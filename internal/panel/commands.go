package panel

// The panel's command catalog: every CLI command and option the panel may
// run, described as data (docs/PANEL.md, P3). The client names a command id
// and typed values; BuildArgv turns them into an argv array from this
// allow-list. Nothing here ever builds a string for a shell.
//
// commands_test.go walks the real Go CLI tree (cli.CommandTree) and fails
// when a command or option has neither an entry here nor a place in
// Excluded, so the catalog cannot silently fall behind the CLI.

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// OptionKind is how an option's value is typed.
type OptionKind string

// The option kinds.
const (
	KindBoolean OptionKind = "boolean"
	KindString  OptionKind = "string"
	KindNumber  OptionKind = "number"
	KindEnum    OptionKind = "enum"
)

// CatalogOption is one option the panel offers. The field order is the key
// order JSON.stringify writes for the TypeScript entries.
type CatalogOption struct {
	// ID is the key in values, e.g. dryRun.
	ID string `json:"id"`
	// Flag is the long flag exactly as the CLI declares it, e.g. --dry-run.
	Flag string     `json:"flag"`
	Kind OptionKind `json:"kind"`
	// Default is what the CLI does when the option is not given (for display
	// only): a string, a float64 or a bool; nil when there is none.
	Default any `json:"default,omitempty"`
	// Dangerous: setting it makes the whole invocation dangerous.
	Dangerous bool `json:"dangerous,omitempty"`
	// Min and Max are the inclusive bounds of a number; nil when unbounded.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// Fractional allows a number that is not whole.
	Fractional bool `json:"fractional,omitempty"`
	// Conflicts holds the option ids that cannot be supplied with this one.
	Conflicts []string `json:"conflicts,omitempty"`
	// Choices holds the accepted values of an enum.
	Choices []string `json:"choices,omitempty"`
	Help    string   `json:"help"`
}

// CatalogArgument is the free-text argument of a command; its id is always goal.
type CatalogArgument struct {
	ID       string `json:"id"`
	Required bool   `json:"required"`
	Help     string `json:"help"`
}

// CommandDanger is a command's own danger marker: dangerous whatever the
// values (Always, `true` in the TypeScript), or unless the named boolean
// option is set (`{unless: 'dryRun'}`).
type CommandDanger struct {
	Always bool
	Unless string
}

// MarshalJSON writes true or {"unless":...}, as the TypeScript value is.
func (d CommandDanger) MarshalJSON() ([]byte, error) {
	if d.Always {
		return []byte("true"), nil
	}
	return json.Marshal(struct {
		Unless string `json:"unless"`
	}{d.Unless})
}

// CatalogCommand is one command the panel may run.
type CatalogCommand struct {
	ID string `json:"id"`
	// Path is the command's words in argv when it is a subcommand
	// (["queue", "add"] for queue-add); nil, the id is the one word.
	Path        []string `json:"path,omitempty"`
	Description string   `json:"description"`
	// Mutating: changes the repository; only one such job may be active.
	Mutating bool `json:"mutating"`
	// Dangerous is the command's own danger marker; nil when it has none.
	Dangerous *CommandDanger `json:"dangerous,omitempty"`
	// AcceptsInput: reads answers from stdin (the spec/plan interview).
	AcceptsInput bool `json:"acceptsInput,omitempty"`
	// Argument is free text passed as one argv element after --.
	Argument *CatalogArgument `json:"argument,omitempty"`
	Options  []CatalogOption  `json:"options"`
}

// Words is the command's words in argv: Path, or the id alone.
func (c *CatalogCommand) Words() []string {
	if c.Path != nil {
		return append([]string{}, c.Path...)
	}
	return []string{c.ID}
}

// Exclusion is a command or option of the CLI the panel deliberately does
// not offer.
type Exclusion struct {
	// Command is the command's words, space-separated for a subcommand.
	Command string `json:"command"`
	// Flag is the excluded option; "" means the whole command is excluded.
	Flag   string `json:"flag,omitempty"`
	Reason string `json:"reason"`
}

func num(f float64) *float64 { return &f }

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

var (
	optConfig   = CatalogOption{ID: "config", Flag: "--config", Kind: KindString, Help: "config file"}
	optPlanFile = CatalogOption{ID: "plan", Flag: "--plan", Kind: KindString, Default: "kalfa.plan.json", Help: "plan file"}
	optModel    = CatalogOption{ID: "model", Flag: "--model", Kind: KindString, Help: "model for the planner"}
	optQuestion = CatalogOption{
		ID: "questions", Flag: "--questions", Kind: KindNumber, Default: float64(6),
		Min: num(1), Max: num(20), Help: "maximum questions to ask",
	}
	optVerbose = CatalogOption{
		ID: "verbose", Flag: "--verbose", Kind: KindBoolean, Default: false,
		Help: "print every command, tool call and gate line as it happens",
	}
)

// Catalog is CATALOG: every command the panel may run.
var Catalog = []CatalogCommand{
	{
		ID:          "doctor",
		Description: "Check that this repository and machine are ready for a run",
		Mutating:    false,
		Options: []CatalogOption{
			optConfig,
			optPlanFile,
			{ID: "json", Flag: "--json", Kind: KindBoolean, Default: false, Help: "machine-readable output"},
		},
	},
	{
		ID:          "init",
		Description: "Write a starter kalfa.yaml, kalfa.plan.json, and the agent skill",
		Mutating:    true,
		Options: []CatalogOption{
			{ID: "force", Flag: "--force", Kind: KindBoolean, Default: false, Dangerous: true, Help: "overwrite existing files"},
		},
	},
	{
		ID:           "spec",
		Description:  "Write docs/PRD.md and docs/SPEC.md by inspecting this repository",
		Mutating:     true,
		AcceptsInput: true,
		Argument:     &CatalogArgument{ID: "goal", Required: true, Help: "what you want built, in a sentence or two"},
		Options: []CatalogOption{
			optModel,
			{ID: "noInterview", Flag: "--no-interview", Kind: KindBoolean, Default: false, Help: "skip the questions"},
			optQuestion,
			{ID: "force", Flag: "--force", Kind: KindBoolean, Default: false, Dangerous: true, Help: "overwrite existing documents"},
		},
	},
	{
		ID:           "plan",
		Description:  "Generate a validated kalfa.plan.json by inspecting this repository",
		Mutating:     true,
		AcceptsInput: true,
		Argument: &CatalogArgument{
			ID: "goal", Required: false,
			Help: "what the run should accomplish; optional once docs/SPEC.md exists",
		},
		Options: []CatalogOption{
			{ID: "out", Flag: "--out", Kind: KindString, Default: "kalfa.plan.json", Help: "where to write the plan"},
			optModel,
			{
				ID: "noInterview", Flag: "--no-interview", Kind: KindBoolean, Default: false,
				Help: "skip the questions and generate straight from the goal",
			},
			optQuestion,
			{ID: "force", Flag: "--force", Kind: KindBoolean, Default: false, Dangerous: true, Help: "overwrite an existing plan file"},
			{
				ID: "printPrompt", Flag: "--print-prompt", Kind: KindBoolean, Default: false,
				Help: "print the planning prompt and exit — no API call",
			},
		},
	},
	{
		ID:          "validate",
		Description: "Check the config and plan without running anything",
		Mutating:    false,
		Options:     []CatalogOption{optConfig, optPlanFile},
	},
	{
		ID:          "run",
		Description: "Run the plan unattended",
		Mutating:    true,
		Dangerous:   &CommandDanger{Unless: "dryRun"},
		Options: []CatalogOption{
			optConfig,
			optPlanFile,
			{ID: "runId", Flag: "--run-id", Kind: KindString, Help: "resume an existing run instead of starting a new one"},
			{ID: "dryRun", Flag: "--dry-run", Kind: KindBoolean, Default: false, Help: "print the execution order and exit"},
			{
				ID: "force", Flag: "--force", Kind: KindBoolean, Default: false, Dangerous: true,
				Help: "take the run lock even if another run appears to hold it",
			},
			{
				ID: "new", Flag: "--new", Kind: KindBoolean, Default: false, Dangerous: true,
				Help: "start a fresh run even though an earlier one was interrupted",
			},
			optVerbose,
			{
				ID: "noArtifacts", Flag: "--no-artifacts", Kind: KindBoolean, Default: false,
				Help: "do not persist per-attempt stdout, gate output or reviews",
			},
		},
	},
	{
		ID:          "auto",
		Description: "Run the plan and follow up on review findings until the chain stops",
		Mutating:    true,
		Dangerous:   &CommandDanger{Always: true},
		Options: []CatalogOption{
			optConfig,
			{ID: "plan", Flag: "--plan", Kind: KindString, Default: "kalfa.plan.json", Help: "initial plan file (default: kalfa.plan.json)"},
			{
				ID: "resume", Flag: "--resume", Kind: KindBoolean, Default: false,
				Conflicts: []string{"plan", "maxRounds", "fixSeverity", "maxCost", "maxGoals", "new"},
				Help:      "continue the most recent unfinished chain using its saved plan and limits",
			},
			{
				ID: "ifNeeded", Flag: "--if-needed", Kind: KindBoolean, Default: false,
				Help: "with --resume: resume the latest chain or queue (with --queue, the latest queue) only if it crashed or stopped interrupted or provider_unavailable; otherwise say why and exit 0",
			},
			{
				ID: "new", Flag: "--new", Kind: KindBoolean, Default: false, Dangerous: true,
				Help: "start a new chain even though the last run is unfinished, marking that run abandoned; with --queue, start a new queue and mark the unfinished queue abandoned",
			},
			{
				ID: "maxRounds", Flag: "--max-rounds", Kind: KindNumber, Min: num(0), Max: num(maxSafeInteger),
				Help: "maximum follow-up rounds after the initial run",
			},
			{
				ID: "fixSeverity", Flag: "--fix-severity", Kind: KindEnum, Choices: []string{"blocker", "major", "minor"},
				Help: "lowest finding severity to follow up",
			},
			{
				ID: "maxCost", Flag: "--max-cost", Kind: KindNumber, Min: num(0), Fractional: true,
				Help: "whole-chain cost ceiling in USD",
			},
			{
				ID: "queue", Flag: "--queue", Kind: KindBoolean, Default: false,
				Conflicts: []string{"plan"},
				Help:      "plan and run each pending goal of kalfa.queue.json, each stacked on the last; --max-cost then caps the whole queue",
			},
			{
				ID: "maxGoals", Flag: "--max-goals", Kind: KindNumber, Min: num(1), Max: num(maxSafeInteger),
				Help: "with --queue: stop after starting this many goals",
			},
			optVerbose,
		},
	},
	{
		ID:          "queue-add",
		Path:        []string{"queue", "add"},
		Description: "Append a pending goal to kalfa.queue.json and print its id",
		Mutating:    true,
		Dangerous:   &CommandDanger{Always: true},
		Argument:    &CatalogArgument{ID: "goal", Required: true, Help: "the sentence the planner gets"},
		Options: []CatalogOption{
			{ID: "spec", Flag: "--spec", Kind: KindString, Help: "repository path to a document the planner must follow"},
		},
	},
	{
		ID:          "status",
		Description: "Where the current run got to",
		Mutating:    false,
		Options: []CatalogOption{
			optPlanFile,
			{ID: "json", Flag: "--json", Kind: KindBoolean, Default: false, Help: "machine-readable output"},
		},
	},
	{
		ID:          "followup",
		Description: "Carry a run's review findings forward: the kalfa.findings.json ledger, a findings list and a follow-up plan",
		Mutating:    true,
		Options: []CatalogOption{
			{ID: "runId", Flag: "--run-id", Kind: KindString, Help: "the run to follow up (default: the most recent one)"},
			{ID: "force", Flag: "--force", Kind: KindBoolean, Default: false, Dangerous: true, Help: "overwrite an existing kalfa.plan.json"},
		},
	},
	{
		ID:          "stop",
		Description: "End the running kalfa process and its descendants; the run stays resumable",
		Mutating:    false,
		Dangerous:   &CommandDanger{Always: true},
		Options:     []CatalogOption{},
	},
	{
		ID:          "contract",
		Description: "Print the autonomy contract handed to every agent",
		Mutating:    false,
		Options:     []CatalogOption{},
	},
}

const liveViewReason = "the panel has its own live view built on the journal; prose output is what the console shows"

// Excluded is EXCLUDED: what the panel leaves out of the CLI, and why.
var Excluded = []Exclusion{
	{Command: "status", Flag: "--watch", Reason: "the panel has its own live view; a watching job would never end on its own"},
	{Command: "status", Flag: "--interval", Reason: "only meaningful with --watch, which the panel does not offer"},
	{Command: "run", Flag: "--jsonl", Reason: liveViewReason},
	{Command: "auto", Flag: "--jsonl", Reason: liveViewReason},
	{Command: "panel", Reason: "the panel is already running; starting another from inside it serves nothing"},
	// `queue add` is catalogued as queue-add; the rest of the group edits or
	// lists the file one goal at a time, which the Queue view does not offer.
	{Command: "queue list", Reason: "the Queue view shows kalfa.queue.json and the queue state; a text listing adds nothing"},
	{Command: "queue remove", Reason: "the panel only appends goals; editing the queue file stays with the CLI"},
	{Command: "queue skip", Reason: "the panel only appends goals; editing the queue file stays with the CLI"},
	{Command: "audit", Reason: "it runs the project's own commands on this machine for up to hours; starting that stays with the CLI"},
	{Command: "snap", Reason: "it is a tool for gates and agents; the panel has no page to photograph"},
	{Command: "gc", Reason: "removing worktrees and artifacts is a deliberate cleanup that stays with the CLI"},
	{Command: "service install", Reason: serviceReason},
	{Command: "service uninstall", Reason: serviceReason},
	{Command: "service status", Reason: serviceReason},
}

const serviceReason = "registering a logon job changes the user's scheduler and stays with the CLI"

// The ArgvError codes.
const (
	ArgvUnknownCommand = "unknown_command"
	ArgvUnknownOption  = "unknown_option"
	ArgvInvalidValue   = "invalid_value"
)

// ArgvError is why BuildArgv refused a command or its values. Message is
// returned to the browser as written.
type ArgvError struct {
	Code    string
	Message string
}

func (e *ArgvError) Error() string { return e.Message }

func argvError(code, message string) *ArgvError { return &ArgvError{Code: code, Message: message} }

// FindCommand is findCommand: the catalog entry with this id, or nil.
func FindCommand(commandID string) *CatalogCommand {
	for i := range Catalog {
		if Catalog[i].ID == commandID {
			return &Catalog[i]
		}
	}
	return nil
}

func (c *CatalogCommand) option(id string) *CatalogOption {
	for i := range c.Options {
		if c.Options[i].ID == id {
			return &c.Options[i]
		}
	}
	return nil
}

// jsValues is a plain JavaScript object read from values: its keys in
// enumeration order and a lookup.
type jsValues struct {
	keys []string
	get  func(key string) (any, bool)
}

// plainObject reads values as a plain object: a *jsstr.Object (the form
// request bodies parse to) or a map[string]any, whose keys enumerate sorted
// since a Go map has no insertion order. Anything else is not one.
func plainObject(values any) (jsValues, bool) {
	switch v := values.(type) {
	case *jsstr.Object:
		if v == nil {
			return jsValues{}, false
		}
		return jsValues{keys: v.Keys(), get: v.Get}, true
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return jsValues{keys: keys, get: func(k string) (any, bool) { x, ok := v[k]; return x, ok }}, true
	}
	return jsValues{}, false
}

func emptyValues() jsValues {
	return jsValues{get: func(string) (any, bool) { return nil, false }}
}

// absent: undefined (a missing key), null and "" all mean "not given".
func absent(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok && s == "" {
		return true
	}
	if o, ok := v.(*jsstr.Object); ok && o == nil {
		return true
	}
	return false
}

// number reads v as a JavaScript number: json.Number (out of range is
// ±Infinity, as JSON.parse reads it), float64 or an integer type.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil {
			if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
				return 0, false
			}
		}
		return f, true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	}
	return 0, false
}

func isFinite(f float64) bool { return !math.IsInf(f, 0) && !math.IsNaN(f) }

func isInteger(f float64) bool { return isFinite(f) && math.Trunc(f) == f }

func checkString(what string, value any) (string, error) {
	s, ok := value.(string)
	if !ok {
		return "", argvError(ArgvInvalidValue, what+" must be a string")
	}
	if strings.HasPrefix(s, "-") {
		return "", argvError(ArgvInvalidValue, what+" must not start with '-' (it would be read as a flag)")
	}
	if strings.Contains(s, "\x00") {
		return "", argvError(ArgvInvalidValue, what+" must not contain a NUL character")
	}
	return s, nil
}

func bound(b *float64, otherwise string) string {
	if b == nil {
		return otherwise
	}
	return validation.FormatNumber(*b)
}

// BuildArgv turns a command id and typed values into the argv that follows
// the CLI entry: [...words, ...flags, "--", goal], where the words are the
// entry's Path, or its id. values is untrusted JSON in jsstr.Parse's form
// (*jsstr.Object, []any, string, json.Number, bool or nil); a map[string]any,
// float64 and int are accepted too (ADR 0278). It returns an *ArgvError for
// an unknown command or option, a value of the wrong type, a number out of
// range, or a string value starting with '-'.
func BuildArgv(commandID string, values any) ([]string, error) {
	command := FindCommand(commandID)
	if command == nil {
		return nil, argvError(ArgvUnknownCommand, "unknown command: "+commandID)
	}
	var vals jsValues
	if absent(values) {
		vals = emptyValues()
	} else {
		var ok bool
		if vals, ok = plainObject(values); !ok {
			return nil, argvError(ArgvInvalidValue, "values must be an object")
		}
	}
	get := func(key string) any { v, _ := vals.get(key); return v }

	argv := command.Words()
	for _, key := range vals.keys {
		if command.Argument != nil && key == command.Argument.ID {
			continue
		}
		if command.option(key) == nil {
			return nil, argvError(ArgvUnknownOption, command.ID+" has no option "+key)
		}
	}

	for _, option := range command.Options {
		value := get(option.ID)
		if absent(value) {
			continue
		}
		what := command.ID + " " + option.Flag
		if value != false {
			for _, id := range option.Conflicts {
				other := get(id)
				if !absent(other) && other != false {
					flag := id
					if o := command.option(id); o != nil {
						flag = o.Flag
					}
					return nil, argvError(ArgvInvalidValue, what+" cannot be used with "+flag)
				}
			}
		}
		switch option.Kind {
		case KindBoolean:
			b, ok := value.(bool)
			if !ok {
				return nil, argvError(ArgvInvalidValue, what+" must be true or false")
			}
			if b {
				argv = append(argv, option.Flag)
			}
		case KindString:
			s, err := checkString(what, value)
			if err != nil {
				return nil, err
			}
			argv = append(argv, option.Flag, s)
		case KindNumber:
			n, ok := number(value)
			if !ok || !(option.Fractional && isFinite(n) || !option.Fractional && isInteger(n)) {
				kind := "a whole number"
				if option.Fractional {
					kind = "a finite number"
				}
				return nil, argvError(ArgvInvalidValue, what+" must be "+kind)
			}
			if (option.Min != nil && n < *option.Min) || (option.Max != nil && n > *option.Max) {
				return nil, argvError(ArgvInvalidValue,
					what+" must be between "+bound(option.Min, "-∞")+" and "+bound(option.Max, "∞"))
			}
			argv = append(argv, option.Flag, validation.FormatNumber(n))
		case KindEnum:
			s, ok := value.(string)
			valid := false
			for _, c := range option.Choices {
				if ok && c == s {
					valid = true
				}
			}
			if !valid {
				return nil, argvError(ArgvInvalidValue, what+" must be one of: "+strings.Join(option.Choices, ", "))
			}
			argv = append(argv, option.Flag, s)
		}
	}

	if arg := command.Argument; arg != nil {
		goal := get(arg.ID)
		if absent(goal) {
			if arg.Required {
				return nil, argvError(ArgvInvalidValue, command.ID+" needs a "+arg.ID)
			}
		} else {
			s, ok := goal.(string)
			if !ok {
				return nil, argvError(ArgvInvalidValue, command.ID+" "+arg.ID+" must be a string")
			}
			if strings.Contains(s, "\x00") {
				return nil, argvError(ArgvInvalidValue, command.ID+" "+arg.ID+" must not contain a NUL character")
			}
			// After --, the CLI reads it as an argument even if it starts with -.
			argv = append(argv, "--", s)
		}
	}
	return argv, nil
}

// IsDangerous is whether running this needs confirm: true: auto, queue-add,
// stop, run without --dry-run, and anything with a dangerous option
// (--force, --new) set. Call it on values BuildArgv has accepted.
func IsDangerous(commandID string, values any) bool {
	command := FindCommand(commandID)
	if command == nil {
		return false
	}
	vals, ok := plainObject(values)
	if !ok {
		vals = emptyValues()
	}
	isTrue := func(key string) bool { v, _ := vals.get(key); return v == true }
	if d := command.Dangerous; d != nil {
		if d.Always || !isTrue(d.Unless) {
			return true
		}
	}
	for _, o := range command.Options {
		if o.Dangerous && isTrue(o.ID) {
			return true
		}
	}
	return false
}
