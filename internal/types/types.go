// Package types holds the shared runtime shapes from src/types.ts that the
// processes, gates, agents and review packages pass between them, plus
// ProviderFailure from src/agents/provider-failure.ts. See ADR 0162.
//
// Struct fields and JSON keys follow the TypeScript interfaces' order and
// names. An optional field is a nil pointer when absent and is omitted from
// JSON; a present field is written even when it holds its zero value.
//
// The run record types (TaskStatus, Phase, AttemptRecord, TaskRecord,
// RunRecord, the replan types) belong to internal/state, which must use the
// types here rather than redefine them.
package types

import "github.com/singoesdeep/kalfa/internal/jsstr"

// ProviderFailure is a diagnosis from a provider's error output
// (src/agents/provider-failure.ts).
type ProviderFailure struct {
	// Kind is ProviderFatal or ProviderTransient.
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// The ProviderFailure kinds.
const (
	ProviderFatal     = "fatal"
	ProviderTransient = "transient"
)

// Feedback is why an attempt failed, fed back verbatim into the next
// attempt's prompt.
type Feedback struct {
	// Kind is "gate", "review" or "agent".
	Kind string `json:"kind"`
	// Source is a human/agent-readable label, e.g. "typecheck" or "reviewer".
	Source string `json:"source"`
	Detail string `json:"detail"`
	// LoadNote, for a gate, says it failed while the machine was under load
	// and may be timing-related (ADR 0314). Empty otherwise.
	LoadNote string `json:"loadNote,omitempty"`
}

// CostQuality is how much a cost figure can be trusted.
//
//   - reported: the vendor's CLI said what it charged (claude).
//   - estimated: the CLI reported tokens, and Kalfa multiplied them by a
//     price table (codex). Right order of magnitude, not a bill.
//   - unknown: nothing usable was reported; the figure is 0 and any total it
//     joins is a floor.
type CostQuality string

// The cost qualities.
const (
	CostReported  CostQuality = "reported"
	CostEstimated CostQuality = "estimated"
	CostUnknown   CostQuality = "unknown"
)

// CostQualityOf is costQualityOf: the quality of a run's cost, from whichever
// field it carries. costKnown predates the three states and is still
// accepted, so a caller written against it keeps meaning what it meant: known
// is reported, not known is unknown. Either argument may be nil (absent).
// An empty costQuality counts as absent, as the TypeScript's truthiness test
// does.
func CostQualityOf(costQuality *CostQuality, costKnown *bool) CostQuality {
	if costQuality != nil && *costQuality != "" {
		return *costQuality
	}
	if costKnown != nil && !*costKnown {
		return CostUnknown
	}
	return CostReported
}

// AgentRun is the outcome of one agent invocation.
type AgentRun struct {
	// A diagnosis from the provider's error output.
	ProviderFailure *ProviderFailure `json:"providerFailure,omitempty"`
	// Final assistant message.
	Text    string  `json:"text"`
	Ok      bool    `json:"ok"`
	CostUsd float64 `json:"costUsd"`
	// See CostQuality. Preferred over CostKnown; absent means derive from it.
	CostQuality *CostQuality `json:"costQuality,omitempty"`
	// Whether CostUsd is real or a placeholder. Superseded by CostQuality and
	// kept so existing callers still work; an estimate counts as known. Read
	// both through Quality (CostQualityOf).
	CostKnown *bool `json:"costKnown,omitempty"`
	// True when the invocation stopped because it reached the budget it was
	// given. The runner treats that as the ceiling being hit, not as a code
	// failure.
	BudgetExceeded *bool   `json:"budgetExceeded,omitempty"`
	DurationMs     float64 `json:"durationMs"`
	// Provider session id, when the provider reports one.
	SessionID *string `json:"sessionId,omitempty"`
	// Non-zero exit or transport failure, as opposed to a task-level failure.
	Error *string `json:"error,omitempty"`
	// Something went wrong that the run survived anyway. Distinct from Error,
	// which means the run did not get what it needed.
	Note *string `json:"note,omitempty"`
	// The command line Kalfa actually spawned, for the operator to reproduce.
	CommandLine *string `json:"commandLine,omitempty"`
	// OS process id, so a live run can be inspected with the usual tools.
	Pid *int `json:"pid,omitempty"`
	// Repo-relative artifact paths holding the untruncated transcript.
	StdoutPath *string `json:"stdoutPath,omitempty"`
	StderrPath *string `json:"stderrPath,omitempty"`
	// Tool/command activity, when the vendor CLI reports any.
	ToolEventsPath *string `json:"toolEventsPath,omitempty"`
	// False when the provider gives no tool-level visibility at all.
	ToolEventsSupported bool `json:"toolEventsSupported"`
	// Wall-clock of the last byte the child produced — a liveness heartbeat.
	LastOutputAt *string `json:"lastOutputAt,omitempty"`
}

// Quality is CostQualityOf(r.CostQuality, r.CostKnown).
func (r AgentRun) Quality() CostQuality {
	return CostQualityOf(r.CostQuality, r.CostKnown)
}

// ToolEvent is one tool call or shell command a builder made, as far as the
// CLI reports it.
type ToolEvent struct {
	At string `json:"at"`
	// 'Bash', 'Edit', 'Read', ... — the vendor's own tool name.
	Name string `json:"name"`
	// A one-line rendering of the arguments: the command, the file path.
	Detail *string `json:"detail,omitempty"`
}

// GateResult is one gate's result on one attempt.
type GateResult struct {
	Name     string `json:"name"`
	Ok       bool   `json:"ok"`
	ExitCode int    `json:"exitCode"`
	// Trimmed combined output — what the next attempt gets to read.
	Output     string  `json:"output"`
	DurationMs float64 `json:"durationMs"`
	// True when the gate never ran because an earlier required gate failed.
	Skipped *bool `json:"skipped,omitempty"`
	// The exact shell command, so the operator can run it themselves.
	Command *string `json:"command,omitempty"`
	// Repo-relative artifact paths holding the full, untrimmed streams.
	StdoutPath *string `json:"stdoutPath,omitempty"`
	StderrPath *string `json:"stderrPath,omitempty"`
	// True when Output is a tail of something longer.
	Truncated *bool `json:"truncated,omitempty"`
	// Set when a heavy gate started on a loaded machine because its bounded
	// wait for the load to drop ran out (ADR 0333): why the machine still
	// read too high. Its timing failures may be the load's.
	StartedUnderLoad *string `json:"startedUnderLoad,omitempty"`
	// Paths of the kept copies of the gate's declared outputs.
	Outputs []string `json:"outputs,omitempty"`
	// Worktree-relative paths of declared outputs that were not kept because
	// of the gate's file or size cap.
	SkippedOutputs []string `json:"skippedOutputs,omitempty"`
	// Path of the kept output of the server the gate ran against, both streams
	// merged.
	ServeLogPath *string `json:"serveLogPath,omitempty"`
}

// ReviewClaim is what kind of claim a finding is making, as the reviewer
// classifies it. ClaimFileChanged means "this diff did something to file" —
// the one class of claim git can settle on its own. Everything else is
// ClaimOther.
type ReviewClaim string

// The review claims.
const (
	ClaimFileChanged ReviewClaim = "file_changed"
	ClaimOther       ReviewClaim = "other"
)

// ClaimCheck is what git had to say about a finding's claim.
type ClaimCheck struct {
	// Status is "supported", "unsupported" or "unverifiable".
	Status string `json:"status"`
	// One line of why, so a discarded finding is never merely asserted away.
	Reason *string `json:"reason,omitempty"`
}

// ReviewFinding is one finding a reviewer reported.
type ReviewFinding struct {
	// Severity is "blocker", "major" or "minor".
	Severity   string  `json:"severity"`
	Summary    string  `json:"summary"`
	File       *string `json:"file,omitempty"`
	Line       *int    `json:"line,omitempty"`
	Suggestion *string `json:"suggestion,omitempty"`
	// How the reviewer classified its own claim. Absent means unclassified.
	Claim *ReviewClaim `json:"claim,omitempty"`
	// Kalfa's mechanical verdict on it. Attached after parsing, never by the
	// model.
	Check *ClaimCheck `json:"check,omitempty"`
}

// The verdicts a reviewer gives on one criterion.
const (
	VerdictMet        = "met"
	VerdictNotMet     = "not met"
	VerdictCannotTell = "cannot tell"
)

// CriterionVerdict is what a reviewer decided about one criterion of a task
// that is checked against criteria instead of tests.
type CriterionVerdict struct {
	// Criterion is the criterion's text.
	Criterion string `json:"criterion"`
	// Verdict is one of the Verdict constants.
	Verdict string `json:"verdict"`
	// Saw is what the reviewer saw, or why there is no verdict of its own.
	Saw string `json:"saw"`
	// Files are the files the verdict is about, as the reviewer named them.
	Files []string `json:"files"`
}

// ReviewResult is the outcome of one review. Its three finding lists are
// always written, as [] when empty.
type ReviewResult struct {
	Findings []ReviewFinding `json:"findings"`
	// Findings at or above the configured blocking severity. Never includes
	// a finding git refuted — see Discarded.
	Blocking []ReviewFinding `json:"blocking"`
	// Findings dropped because the diff does not contain what they claim it
	// does. Reported everywhere and enforced nowhere.
	Discarded []ReviewFinding `json:"discarded"`
	CostUsd   float64         `json:"costUsd"`
	// See AgentRun.CostQuality.
	CostQuality *CostQuality `json:"costQuality,omitempty"`
	// Legacy form of CostQuality — see AgentRun.CostKnown.
	CostKnown *bool `json:"costKnown,omitempty"`
	// The reviewer stopped because it reached its budget.
	BudgetExceeded *bool   `json:"budgetExceeded,omitempty"`
	DurationMs     float64 `json:"durationMs"`
	// Set when the reviewer itself failed to run or returned unparseable
	// output.
	Error *string `json:"error,omitempty"`
	// Set when the review succeeded by a route worth reporting.
	Note *string `json:"note,omitempty"`
	// Repo-relative path to the reviewer's untruncated response.
	RawPath *string `json:"rawPath,omitempty"`
	// Repo-relative path to the parsed findings, every severity included.
	FindingsPath *string `json:"findingsPath,omitempty"`
}

// Quality is CostQualityOf(r.CostQuality, r.CostKnown).
func (r ReviewResult) Quality() CostQuality {
	return CostQualityOf(r.CostQuality, r.CostKnown)
}

// MarshalJSON writes the three finding lists as [] when they are nil, and
// the rest as JSON.stringify does: no HTML escaping, U+2028 and U+2029 raw.
// An encoder that HTML-escapes still escapes the result; one that does not
// leaves it as written.
func (r ReviewResult) MarshalJSON() ([]byte, error) {
	type plain ReviewResult
	p := plain(r)
	if p.Findings == nil {
		p.Findings = []ReviewFinding{}
	}
	if p.Blocking == nil {
		p.Blocking = []ReviewFinding{}
	}
	if p.Discarded == nil {
		p.Discarded = []ReviewFinding{}
	}
	text, err := jsstr.Marshal(p)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

// CodexSearch is where the codex CLI takes its flag for web search.
type CodexSearch string

// The values of CodexSearch.
const (
	// CodexSearchNone is a codex without the flag, and any other provider.
	CodexSearchNone CodexSearch = ""
	// CodexSearchExec is a flag of `codex exec`.
	CodexSearchExec CodexSearch = "exec"
	// CodexSearchTopLevel is a flag of `codex` itself, before `exec`.
	CodexSearchTopLevel CodexSearch = "top level"
)
