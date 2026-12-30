// Package config ports src/config: the kalfa.yaml schema, its defaults and
// its validation.
//
// The schema is hand-written (docs/GOPORT.md forbids a schema library) and
// reproduces zod's issues through internal/validation. Optional fields are
// pointers, or nil slices, so that absent stays distinguishable from a zero
// value or an empty list, as it is in the TypeScript output (ADR 0156).
package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// irreversible ports IRREVERSIBLE in src/config/schema.ts.
var irreversible = []string{
	"git push",
	"git push:*",
	"git reset --hard:*",
	"git clean:*",
	"git rebase:*",
	"git filter-branch:*",
	"git stash drop:*",
	"git stash clear:*",
	"npm publish:*",
	"pnpm publish:*",
	"yarn publish:*",
}

// DefaultDenyCommands are the commands a builder must not run, whatever its
// permission mode: each git and publish rule for Bash, `rm -rf`, then each
// again for PowerShell (DEFAULT_DENY_COMMANDS).
var DefaultDenyCommands = func() []string {
	out := make([]string, 0, 2*len(irreversible)+1)
	for _, c := range irreversible {
		out = append(out, "Bash("+c+")")
	}
	out = append(out, "Bash(rm -rf:*)")
	for _, c := range irreversible {
		out = append(out, "PowerShell("+c+")")
	}
	return out
}()

// DefaultProtectedPaths is copied verbatim from DEFAULT_PROTECTED_PATHS in
// src/gates/protected.ts, which src/config/schema.ts imports for the
// protected_paths default. internal/gates (G2) must re-export this one
// rather than define a second copy.
var DefaultProtectedPaths = []string{
	"**/*.test.*",
	"**/*.spec.*",
	"**/test/**",
	"**/tests/**",
	"**/__tests__/**",
	"**/check.*",
	"**/conftest.py",
}

// DefaultFollowupMaxFindingsPerTask is DEFAULT_FOLLOWUP_MAX_FINDINGS_PER_TASK.
const DefaultFollowupMaxFindingsPerTask = 6

// Providers are ProviderSchema's options: the providers of every agent but
// agents.artist.
var Providers = []string{"claude", "codex"}

// ProviderCommand is the provider of an agent that is a command line of the
// user's own. Only agents.artist accepts it: the rest of the code treats a
// provider that is not claude as codex (ADR 0342).
const ProviderCommand = "command"

// artistProviders are the providers agents.artist accepts.
var artistProviders = []string{"claude", "codex", ProviderCommand}

// Capabilities are what an agent's `capabilities` may list: it can look at
// an image file, search and fetch web pages, and write a raster image.
var Capabilities = []string{"see", "web", "image_gen"}

var (
	permissionModes = []string{"acceptEdits", "bypassPermissions", "dontAsk", "auto"}
	sandboxes       = []string{"read-only", "workspace-write", "danger-full-access"}
	severities      = []string{"blocker", "major", "minor"}
	churnActions    = []string{"block", "land"}
	notifyEvents    = []string{"completed", "blocked", "failed"}
	isolationModes  = []string{"worktree", "none"}
)

// Price is a PriceSchema row: per-million-token prices.
type Price struct {
	InputPerMtok       float64  `json:"input_per_mtok"`
	CachedInputPerMtok *float64 `json:"cached_input_per_mtok,omitempty"`
	OutputPerMtok      float64  `json:"output_per_mtok"`
}

func ptr[T any](v T) *T { return &v }

// DefaultPricing is DEFAULT_PRICING: built-in estimates keyed by model id,
// with the provider name as the fallback for the CLI's default model.
var DefaultPricing = map[string]Price{
	"codex":       {InputPerMtok: 1.25, CachedInputPerMtok: ptr(0.125), OutputPerMtok: 10},
	"gpt-5":       {InputPerMtok: 1.25, CachedInputPerMtok: ptr(0.125), OutputPerMtok: 10},
	"gpt-5-codex": {InputPerMtok: 1.25, CachedInputPerMtok: ptr(0.125), OutputPerMtok: 10},
	"gpt-5-mini":  {InputPerMtok: 0.25, CachedInputPerMtok: ptr(0.025), OutputPerMtok: 2},
}

// ClaudeReviewerAllowedTools is CLAUDE_REVIEWER_ALLOWED_TOOLS.
var ClaudeReviewerAllowedTools = []string{
	"Read",
	"Grep",
	"Glob",
	"Bash(git diff:*)",
	"Bash(git log:*)",
	"Bash(git show:*)",
	"Bash(git status:*)",
}

// ClaudeReviewerDisallowedTools is CLAUDE_REVIEWER_DISALLOWED_TOOLS.
var ClaudeReviewerDisallowedTools = []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}

// ClaudeReviewerTools is CLAUDE_REVIEWER_TOOLS.
var ClaudeReviewerTools = []string{"Read", "Grep", "Glob", "Bash"}

// ClaudeResearcherTools are the tools a claude researcher has.
var ClaudeResearcherTools = []string{"WebSearch", "WebFetch", "Read", "Grep", "Glob", "Write", "Edit"}

// ClaudeResearcherAllowedTools are the tools a claude researcher may use.
// Under dontAsk nothing else runs, so the path on Write and Edit is what
// keeps it out of the code. Claude Code matches every file write against the
// Edit rule; the Write rule states the same limit for a reader.
var ClaudeResearcherAllowedTools = []string{
	"WebSearch",
	"WebFetch",
	"Read",
	"Grep",
	"Glob",
	"Write(docs/research/**)",
	"Edit(docs/research/**)",
}

// ClaudeResearcherDisallowedTools are the tools denied to a claude
// researcher, which reads pages nobody vouches for.
var ClaudeResearcherDisallowedTools = []string{"Bash", "PowerShell", "MultiEdit", "NotebookEdit"}

// SeverityRank is SEVERITY_RANK.
var SeverityRank = map[string]int{
	"minor":   1,
	"major":   2,
	"blocker": 3,
}

// Agent is AgentSchema. Nil pointers and nil slices are absent optionals.
type Agent struct {
	Provider           string   `json:"provider"`
	Model              *string  `json:"model,omitempty"`
	PermissionMode     string   `json:"permission_mode"`
	Sandbox            string   `json:"sandbox"`
	MaxTurns           *int     `json:"max_turns,omitempty"`
	AllowedTools       []string `json:"allowed_tools,omitzero"`
	DisallowedTools    []string `json:"disallowed_tools,omitzero"`
	Tools              []string `json:"tools,omitzero"`
	StrictMCPConfig    *bool    `json:"strict_mcp_config,omitempty"`
	AddDirs            []string `json:"add_dirs"`
	SystemPromptAppend *string  `json:"system_prompt_append,omitempty"`
	TimeoutMs          int      `json:"timeout_ms"`
	// Capabilities narrows what the agent is taken to be able to do. Nil
	// means unset, whatever is detected; an empty list means nothing. The
	// two marshal differently, so omitzero and not omitempty (ADR 0342).
	Capabilities []string `json:"capabilities,omitzero"`
	// Command is the command template of provider `command`: see
	// ExpandCommand. Nil for every other provider.
	Command *string `json:"command,omitempty"`
}

// Gate is GateSchema.
type Gate struct {
	Name           string `json:"name"`
	Run            string `json:"run"`
	Required       bool   `json:"required"`
	TimeoutMs      int    `json:"timeout_ms"`
	MaxOutputChars int    `json:"max_output_chars"`
	// Heavy says the gate takes one of policy.gate_slots while it runs in a
	// run with parallel lanes. Nil means unset, which is heavy: see IsHeavy.
	// A pointer, so a config without the key parses to the same value it
	// always did (ADR 0312).
	Heavy *bool `json:"heavy,omitempty"`
	// Outputs are globs, relative to the task's worktree and with forward
	// slashes, of the files the gate produces. Absent and empty both mean no
	// outputs, so an empty list is not marshalled (ADR 0335).
	Outputs []string `json:"outputs,omitempty"`
	// MaxOutputFiles caps how many output files are kept. Nil means unset,
	// which is 50: see OutputFileCap.
	MaxOutputFiles *int `json:"max_output_files,omitempty"`
	// MaxOutputMB caps the total size of the kept output files, in MB of
	// 1024*1024 bytes. Nil means unset, which is 20: see OutputByteCap.
	MaxOutputMB *int `json:"max_output_mb,omitempty"`
	// Serve is the server the gate runs against. Nil means the gate has none.
	Serve *GateServe `json:"serve,omitempty"`
}

// GateServe is a gate's serve block: a command that starts the app, and how
// to tell that it is ready. Run and ReadyURL may contain the literal text
// {port}, which stands for the port the server is given.
type GateServe struct {
	Run            string `json:"run"`
	ReadyURL       string `json:"ready_url"`
	ReadyTimeoutMs int    `json:"ready_timeout_ms"`
}

// IsHeavy is whether the gate takes a gate slot: every gate is heavy unless
// it says heavy: false.
func (g Gate) IsHeavy() bool {
	return g.Heavy == nil || *g.Heavy
}

// DefaultMaxOutputFiles is a gate's max_output_files when it is unset.
const DefaultMaxOutputFiles = 50

// OutputFileCap is the gate's max_output_files, or its default of 50.
func (g Gate) OutputFileCap() int {
	if g.MaxOutputFiles == nil {
		return DefaultMaxOutputFiles
	}
	return *g.MaxOutputFiles
}

// DefaultMaxOutputMB is a gate's max_output_mb when it is unset.
const DefaultMaxOutputMB = 20

// OutputByteCap is the gate's max_output_mb, or its default of 20, in bytes.
func (g Gate) OutputByteCap() int64 {
	mb := DefaultMaxOutputMB
	if g.MaxOutputMB != nil {
		mb = *g.MaxOutputMB
	}
	return int64(mb) * 1024 * 1024
}

// Policy is PolicySchema.
type Policy struct {
	MaxAttempts                 int      `json:"max_attempts"`
	Review                      bool     `json:"review"`
	BlockingSeverity            string   `json:"blocking_severity"`
	OnReviewChurn               string   `json:"on_review_churn"`
	ReviewSecondOpinion         bool     `json:"review_second_opinion"`
	VerifyReviewClaims          bool     `json:"verify_review_claims"`
	CommitPerTask               bool     `json:"commit_per_task"`
	Branch                      string   `json:"branch"`
	UseCurrentBranch            bool     `json:"use_current_branch"`
	StashFailedWork             bool     `json:"stash_failed_work"`
	AbortAfterConsecutiveBlocks int      `json:"abort_after_consecutive_blocks"`
	ProviderWaitMinutes         float64  `json:"provider_wait_minutes"`
	MaxRunCostUsd               *float64 `json:"max_run_cost_usd,omitempty"`
	MaxChainCostUsd             *float64 `json:"max_chain_cost_usd,omitempty"`
	ProtectedPaths              []string `json:"protected_paths"`
	Replan                      bool     `json:"replan"`
	MaxReplans                  int      `json:"max_replans"`
	MaxFollowupRounds           int      `json:"max_followup_rounds"`
	FollowupMaxFindingsPerTask  int      `json:"followup_max_findings_per_task"`
	MaxTaskCostUsd              *float64 `json:"max_task_cost_usd,omitempty"`
	DenyCommands                []string `json:"deny_commands"`
	Parallel                    int      `json:"parallel"`
	// GateSlots is how many lanes may run heavy gates at once. Nil means
	// unset, which is 1: see Slots (ADR 0312).
	GateSlots *int `json:"gate_slots,omitempty"`
	// MachineGateSlots is how many heavy gates may run at once across every
	// Kalfa process of the user on this machine, at any parallel. Nil means
	// unset, which is 1; 0 turns the machine-wide slots off: see
	// MachineSlots (ADR 0331).
	MachineGateSlots *int `json:"machine_gate_slots,omitempty"`
	// MinFreeMemoryMB is the free physical memory, in MB, below which a
	// new lane or a heavy gate waits: in a run with parallel lanes (ADR
	// 0314), and at parallel 1 for at most gate_load_wait_max_ms (ADR 0333).
	// Nil means unset, which is 25% of the machine's total.
	MinFreeMemoryMB *int `json:"min_free_memory_mb,omitempty"`
	// MaxCPUBusy is the CPU busy fraction, 0 to 1, above which a new lane or
	// a heavy gate waits, and above which a failed gate is said to have
	// failed under load. Nil means unset, which is 0.9: see CPUBusyLimit.
	MaxCPUBusy *float64 `json:"max_cpu_busy,omitempty"`
	// GateLoadWaitMaxMs bounds how long a heavy gate of a run at parallel 1
	// waits for the machine's load to drop before it starts anyway, under
	// load. Nil means unset, which is 300000 (5 minutes); 0 turns the wait
	// off: see GateLoadWaitMax (ADR 0333).
	GateLoadWaitMaxMs *int `json:"gate_load_wait_max_ms,omitempty"`
	// ReviewBudgetShare is the share, 0 to 0.9, of max_task_cost_usd kept
	// for a reviewed task's review: the builder may not spend into it. Nil
	// means unset, which is 0.2: see ReviewReserveShare (ADR 0323).
	ReviewBudgetShare *float64 `json:"review_budget_share,omitempty"`
	// Web allows research tasks, whose researcher reads the web. Nil means
	// unset, which is false: see WebOn.
	Web *bool `json:"web,omitempty"`
	// WebAllow and WebDeny are host globs, checked by hostGlob. Absent and
	// empty both mean no entries, so an empty list is not marshalled (ADR
	// 0371).
	WebAllow []string `json:"web_allow,omitempty"`
	WebDeny  []string `json:"web_deny,omitempty"`
	// WebSnapshotMaxMB caps the source snapshots committed for one research
	// task, in MB of 1024*1024 bytes. Nil means unset, which is 10: see
	// SnapshotByteCap.
	WebSnapshotMaxMB *int `json:"web_snapshot_max_mb,omitempty"`
}

// WebOn is policy.web, or its default of false.
func (p Policy) WebOn() bool { return p.Web != nil && *p.Web }

// DefaultWebSnapshotMaxMB is policy.web_snapshot_max_mb when it is unset.
const DefaultWebSnapshotMaxMB = 10

// SnapshotByteCap is policy.web_snapshot_max_mb, or its default of 10, in
// bytes.
func (p Policy) SnapshotByteCap() int64 {
	mb := DefaultWebSnapshotMaxMB
	if p.WebSnapshotMaxMB != nil {
		mb = *p.WebSnapshotMaxMB
	}
	return int64(mb) * 1024 * 1024
}

// DefaultReviewBudgetShare is policy.review_budget_share when it is unset.
const DefaultReviewBudgetShare = 0.2

// ReviewReserveShare is policy.review_budget_share, or its default of 0.2.
// It applies only to a task that is reviewed; the caller decides that.
func (p Policy) ReviewReserveShare() float64 {
	if p.ReviewBudgetShare == nil {
		return DefaultReviewBudgetShare
	}
	return *p.ReviewBudgetShare
}

// DefaultMaxCPUBusy is policy.max_cpu_busy when it is unset.
const DefaultMaxCPUBusy = 0.9

// CPUBusyLimit is policy.max_cpu_busy, or its default of 0.9.
func (p Policy) CPUBusyLimit() float64 {
	if p.MaxCPUBusy == nil {
		return DefaultMaxCPUBusy
	}
	return *p.MaxCPUBusy
}

// DefaultGateLoadWaitMaxMs is policy.gate_load_wait_max_ms when it is
// unset: 5 minutes.
const DefaultGateLoadWaitMaxMs = 300_000

// GateLoadWaitMax is policy.gate_load_wait_max_ms, or its default of 5
// minutes, as a duration. 0 means a heavy gate at parallel 1 does not wait
// on the machine's load.
func (p Policy) GateLoadWaitMax() time.Duration {
	ms := DefaultGateLoadWaitMaxMs
	if p.GateLoadWaitMaxMs != nil {
		ms = *p.GateLoadWaitMaxMs
	}
	return time.Duration(ms) * time.Millisecond
}

// DefaultGateSlots is policy.gate_slots when it is unset.
const DefaultGateSlots = 1

// Slots is policy.gate_slots, or its default of 1.
func (p Policy) Slots() int {
	if p.GateSlots == nil {
		return DefaultGateSlots
	}
	return *p.GateSlots
}

// DefaultMachineGateSlots is policy.machine_gate_slots when it is unset.
const DefaultMachineGateSlots = 1

// MachineSlots is policy.machine_gate_slots, or its default of 1. 0 means
// no machine-wide slots.
func (p Policy) MachineSlots() int {
	if p.MachineGateSlots == nil {
		return DefaultMachineGateSlots
	}
	return *p.MachineGateSlots
}

// Observability is ObservabilitySchema.
type Observability struct {
	Artifacts      bool     `json:"artifacts"`
	CapturePrompts bool     `json:"capture_prompts"`
	RedactPatterns []string `json:"redact_patterns"`
}

// Notify is NotifySchema.
type Notify struct {
	Command   *string  `json:"command,omitempty"`
	On        []string `json:"on"`
	TimeoutMs int      `json:"timeout_ms"`
}

// GC is IsolationSchema's gc block.
type GC struct {
	Keep          *int     `json:"keep,omitempty"`
	OlderThanDays *float64 `json:"older_than_days,omitempty"`
	Artifacts     *bool    `json:"artifacts,omitempty"`
	Auto          bool     `json:"auto"`
}

// Isolation is IsolationSchema. Dir is nil for null, its default.
type Isolation struct {
	Mode           string   `json:"mode"`
	Dir            *string  `json:"dir"`
	Setup          []string `json:"setup"`
	SetupTimeoutMs int      `json:"setup_timeout_ms"`
	Keep           bool     `json:"keep"`
	GC             *GC      `json:"gc,omitempty"`
}

// Autopilot is AutopilotSchema. MaxCostUsd is nil for null, its default.
type Autopilot struct {
	FixSeverity string   `json:"fix_severity"`
	MaxRounds   int      `json:"max_rounds"`
	StallRounds int      `json:"stall_rounds"`
	MaxCostUsd  *float64 `json:"max_cost_usd"`
}

// Agents is the agents block of ConfigSchema.
type Agents struct {
	Builder  Agent  `json:"builder"`
	Planner  *Agent `json:"planner,omitempty"`
	Reviewer *Agent `json:"reviewer,omitempty"`
	// Artist makes images; nil when none is configured.
	Artist *Agent `json:"artist,omitempty"`
	// Researcher reads the web; nil when none is configured, and never
	// filled in, so web access stays off until someone asks for it.
	Researcher *Agent `json:"researcher,omitempty"`
}

// Config is ConfigSchema: a parsed kalfa.yaml with every default filled in.
type Config struct {
	Agents        Agents           `json:"agents"`
	Gates         []Gate           `json:"gates"`
	Policy        Policy           `json:"policy"`
	Autopilot     Autopilot        `json:"autopilot"`
	Observability Observability    `json:"observability"`
	Notify        Notify           `json:"notify"`
	Isolation     Isolation        `json:"isolation"`
	Pricing       map[string]Price `json:"pricing"`
}

// ApplyReviewerDefaults ports applyReviewerDefaults: it fills in a claude
// reviewer's read-only defaults on the raw (decoded, unparsed) agent, for the
// keys the user left out. Anything that is not an object with provider
// "claude" is returned unchanged. The input is never modified.
func ApplyReviewerDefaults(raw any) any {
	agent, ok := validation.AsObject(raw)
	if !ok {
		return raw
	}
	if p, ok := agent["provider"].(string); !ok || p != "claude" {
		return raw
	}
	out := make(map[string]any, len(agent)+5)
	for k, v := range agent {
		out[k] = v
	}
	// `!== undefined` in the TypeScript: a key that is present, even as null,
	// counts as given.
	has := func(key string) bool { _, ok := agent[key]; return ok }
	if !has("permission_mode") {
		out["permission_mode"] = "dontAsk"
	}
	if !has("strict_mcp_config") {
		out["strict_mcp_config"] = true
	}
	if !has("allowed_tools") && !has("disallowed_tools") && !has("tools") {
		out["tools"] = toAny(ClaudeReviewerTools)
		out["allowed_tools"] = toAny(ClaudeReviewerAllowedTools)
		out["disallowed_tools"] = toAny(ClaudeReviewerDisallowedTools)
	}
	return out
}

// ApplyBuilderDefaults fills in a claude builder's defaults on the raw
// (decoded, unparsed) agent, for the keys the user left out: today only
// strict_mcp_config, true, so the builder loads none of the user's MCP
// servers (ADR 0315). An explicit strict_mcp_config, even false or null,
// is kept. Anything that is not an object with provider "claude" is
// returned unchanged. The input is never modified.
func ApplyBuilderDefaults(raw any) any {
	agent, ok := validation.AsObject(raw)
	if !ok {
		return raw
	}
	if p, ok := agent["provider"].(string); !ok || p != "claude" {
		return raw
	}
	if _, given := agent["strict_mcp_config"]; given {
		return raw
	}
	out := make(map[string]any, len(agent)+1)
	for k, v := range agent {
		out[k] = v
	}
	out["strict_mcp_config"] = true
	return out
}

// ApplyResearcherDefaults fills in a researcher's defaults on the raw
// (decoded, unparsed) agent, for the keys the user left out. A claude
// researcher gets the builder's model when the builder is claude too, and may
// search, fetch, read and write under docs/research/ only. Each tool list is
// filled on its own, unlike the reviewer's: setting one must not hand Bash to
// an agent that reads untrusted pages. A codex researcher gets the read-only
// sandbox (ADR 0342). Anything else is returned unchanged. The inputs are
// never modified.
func ApplyResearcherDefaults(raw, rawBuilder any) any {
	agent, ok := validation.AsObject(raw)
	if !ok {
		return raw
	}
	defaults := map[string]any{}
	switch agent["provider"] {
	case "claude":
		defaults["permission_mode"] = "dontAsk"
		defaults["strict_mcp_config"] = true
		defaults["tools"] = toAny(ClaudeResearcherTools)
		defaults["allowed_tools"] = toAny(ClaudeResearcherAllowedTools)
		defaults["disallowed_tools"] = toAny(ClaudeResearcherDisallowedTools)
		if builder, ok := validation.AsObject(rawBuilder); ok && builder["provider"] == "claude" {
			// A model that is not a string is the builder's issue to report.
			if model, ok := builder["model"].(string); ok {
				defaults["model"] = model
			}
		}
	case "codex":
		defaults["sandbox"] = "read-only"
	default:
		return raw
	}
	out := make(map[string]any, len(agent)+len(defaults))
	for k, v := range defaults {
		out[k] = v
	}
	for k, v := range agent {
		out[k] = v
	}
	return out
}

func toAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

var agentKeys = []string{"provider", "model", "permission_mode", "sandbox", "max_turns", "allowed_tools", "disallowed_tools", "tools", "strict_mcp_config", "add_dirs", "system_prompt_append", "timeout_ms", "capabilities", "command"}

func (p *parser) agent(v any, path []string) (Agent, validation.Status) {
	return p.agentOf(v, path, Providers)
}

// agentOf parses an agent whose provider is one of providers.
func (p *parser) agentOf(v any, path []string, providers []string) (Agent, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Agent{}, validation.Aborted
	}
	var a Agent
	if raw, at, present := o.get("provider"); present {
		s, st := p.enum(raw, at, providers)
		o.merge(st)
		a.Provider = s
	} else {
		o.fail(validation.Required(at))
	}
	a.Model = o.optStr("model", 0)
	a.PermissionMode = o.enum("permission_mode", permissionModes, "bypassPermissions")
	a.Sandbox = o.enum("sandbox", sandboxes, "workspace-write")
	a.MaxTurns = o.optInt("max_turns", positive)
	a.AllowedTools = o.optStrs("allowed_tools", 0, 0)
	a.DisallowedTools = o.optStrs("disallowed_tools", 0, 0)
	a.Tools = o.optStrs("tools", 1, 1)
	a.StrictMCPConfig = o.optBool("strict_mcp_config")
	a.AddDirs = o.strs("add_dirs", 0, 0, nil)
	a.SystemPromptAppend = o.optStr("system_prompt_append", 0)
	a.TimeoutMs = o.integer("timeout_ms", positive, 30*60*1000)
	if raw, at, present := o.get("capabilities"); present {
		list, st := array(p, raw, at, 0, func(item any, itemPath []string) (string, validation.Status) {
			return p.enum(item, itemPath, Capabilities)
		})
		o.merge(st)
		a.Capabilities = list
	}
	a.Command = o.optStr("command", 0)
	// A provider that is missing or unknown already has its own issue.
	if a.Provider != "" {
		o.commandRules(a)
	}
	return a, o.close(agentKeys)
}

// commandRules checks what provider `command` requires, and that no other
// provider has a command.
func (o *object) commandRules(a Agent) {
	raw, at, given := o.get("command")
	if a.Provider != ProviderCommand {
		if given {
			o.fail(validation.Custom(at, "only provider `command` takes a command, not `"+a.Provider+"`"))
		}
		return
	}
	if !given {
		o.fail(validation.Required(at))
	} else if text, ok := raw.(string); ok {
		for _, problem := range commandProblems(text) {
			o.fail(validation.Custom(at, problem))
		}
	}
	// Nothing can be detected about a command, so it has to say.
	if _, at, given := o.get("capabilities"); !given {
		o.fail(validation.Required(at))
	}
}

var gateKeys = []string{"name", "run", "required", "timeout_ms", "max_output_chars", "heavy", "outputs", "max_output_files", "max_output_mb", "serve"}

func (p *parser) gate(v any, path []string) (Gate, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Gate{}, validation.Aborted
	}
	var g Gate
	g.Name = o.requiredStr("name", 1)
	g.Run = o.requiredStr("run", 1)
	g.Required = o.boolean("required", true)
	g.TimeoutMs = o.integer("timeout_ms", positive, 10*60*1000)
	g.MaxOutputChars = o.integer("max_output_chars", positive, 6000)
	g.Heavy = o.optBool("heavy")
	g.Outputs = o.optStrs("outputs", 0, 1)
	g.MaxOutputFiles = o.optInt("max_output_files", positive)
	g.MaxOutputMB = o.optInt("max_output_mb", positive)
	if raw, at, present := o.get("serve"); present {
		serve, st := p.gateServe(raw, at)
		o.merge(st)
		g.Serve = &serve
	}
	return g, o.close(gateKeys)
}

var gateServeKeys = []string{"run", "ready_url", "ready_timeout_ms"}

func (p *parser) gateServe(v any, path []string) (GateServe, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return GateServe{}, validation.Aborted
	}
	var c GateServe
	c.Run = o.requiredStr("run", 1)
	c.ReadyURL = o.requiredStr("ready_url", 1)
	c.ReadyTimeoutMs = o.integer("ready_timeout_ms", positive, 2*60*1000)
	return c, o.close(gateServeKeys)
}

// requiredStr is a z.string() field with no default.
func (o *object) requiredStr(key string, minLen int) string {
	v, path, ok := o.get(key)
	if !ok {
		o.fail(validation.Required(path))
		return ""
	}
	s, st := o.p.string(v, path, minLen)
	o.merge(st)
	return s
}

// requiredNum is a z.number() field with no default.
func (o *object) requiredNum(key string, c numberChecks) float64 {
	v, path, ok := o.get(key)
	if !ok {
		o.fail(validation.Required(path))
		return 0
	}
	f, st := o.p.number(v, path, c)
	o.merge(st)
	return f
}

var policyKeys = []string{"max_attempts", "review", "blocking_severity", "on_review_churn", "review_second_opinion", "verify_review_claims", "commit_per_task", "branch", "use_current_branch", "stash_failed_work", "abort_after_consecutive_blocks", "provider_wait_minutes", "max_run_cost_usd", "max_chain_cost_usd", "protected_paths", "replan", "max_replans", "max_followup_rounds", "followup_max_findings_per_task", "max_task_cost_usd", "deny_commands", "parallel", "gate_slots", "machine_gate_slots", "min_free_memory_mb", "max_cpu_busy", "gate_load_wait_max_ms", "review_budget_share", "web", "web_allow", "web_deny", "web_snapshot_max_mb"}

// policy also returns parallel as zod parsed it: the superRefine runs on a
// value that only failed int(), and prints it as JavaScript would (1.5).
func (p *parser) policy(v any, path []string) (Policy, float64, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Policy{}, 0, validation.Aborted
	}
	var c Policy
	c.MaxAttempts = o.integer("max_attempts", atLeast(1), 3)
	c.Review = o.boolean("review", true)
	c.BlockingSeverity = o.enum("blocking_severity", severities, "major")
	c.OnReviewChurn = o.enum("on_review_churn", churnActions, "block")
	c.ReviewSecondOpinion = o.boolean("review_second_opinion", true)
	c.VerifyReviewClaims = o.boolean("verify_review_claims", true)
	c.CommitPerTask = o.boolean("commit_per_task", true)
	c.Branch = o.str("branch", 0, "kalfa/{run_id}")
	c.UseCurrentBranch = o.boolean("use_current_branch", false)
	c.StashFailedWork = o.boolean("stash_failed_work", true)
	c.AbortAfterConsecutiveBlocks = o.integer("abort_after_consecutive_blocks", atLeast(1), 3)
	wait := atLeast(0)
	wait.finite = true
	c.ProviderWaitMinutes = o.num("provider_wait_minutes", wait, 180)
	c.MaxRunCostUsd = o.optNum("max_run_cost_usd", positive)
	c.MaxChainCostUsd = o.optNum("max_chain_cost_usd", positive)
	c.ProtectedPaths = o.strs("protected_paths", 0, 0, DefaultProtectedPaths)
	c.Replan = o.boolean("replan", true)
	c.MaxReplans = o.integer("max_replans", atLeast(0), 2)
	c.MaxFollowupRounds = o.integer("max_followup_rounds", atLeast(1), 3)
	c.FollowupMaxFindingsPerTask = o.integer("followup_max_findings_per_task", atLeast(1), DefaultFollowupMaxFindingsPerTask)
	c.MaxTaskCostUsd = o.optNum("max_task_cost_usd", positive)
	c.DenyCommands = o.strs("deny_commands", 0, 0, DefaultDenyCommands)
	parallel := o.num("parallel", atLeast(1).int(), 1)
	c.Parallel = toInt(parallel)
	c.GateSlots = o.optInt("gate_slots", atLeast(1).int())
	c.MachineGateSlots = o.optInt("machine_gate_slots", atLeast(0).int())
	c.MinFreeMemoryMB = o.optInt("min_free_memory_mb", atLeast(0).int())
	c.MaxCPUBusy = o.optNum("max_cpu_busy", numberChecks{hasMin: true, min: 0, hasMax: true, max: 1, maxInclusive: true})
	c.GateLoadWaitMaxMs = o.optInt("gate_load_wait_max_ms", atLeast(0).int())
	c.ReviewBudgetShare = o.optNum("review_budget_share",
		numberChecks{hasMin: true, min: 0, inclusive: true, hasMax: true, max: 0.9, maxInclusive: true})
	c.Web = o.optBool("web")
	c.WebAllow = o.hostGlobs("web_allow")
	c.WebDeny = o.hostGlobs("web_deny")
	c.WebSnapshotMaxMB = o.optInt("web_snapshot_max_mb", positive)
	return c, parallel, o.close(policyKeys)
}

// hostGlob matches a host name that may contain `*`. The entries become
// command line permission rules, so nothing that could end or extend a rule
// is let through.
var hostGlob = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)

// hostGlobs is an optional policy list of host globs: nil when absent.
func (o *object) hostGlobs(key string) []string {
	raw, at, present := o.get(key)
	if !present {
		return nil
	}
	list, st := array(o.p, raw, at, 0, func(item any, itemPath []string) (string, validation.Status) {
		s, st := o.p.string(item, itemPath, 0)
		if st == validation.Valid && !hostGlob.MatchString(s) {
			o.p.add(validation.Custom(itemPath, fmt.Sprintf("policy.%s entry %q must be a host name such as example.com or *.example.com: "+
				"only letters, digits, `.`, `-`, `_` and `*`, with no scheme, port or path", key, s)))
			st = validation.Dirty
		}
		return s, st
	})
	o.merge(st)
	return list
}

var observabilityKeys = []string{"artifacts", "capture_prompts", "redact_patterns"}

func (p *parser) observability(v any, path []string) (Observability, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Observability{}, validation.Aborted
	}
	var c Observability
	c.Artifacts = o.boolean("artifacts", true)
	c.CapturePrompts = o.boolean("capture_prompts", false)
	c.RedactPatterns = o.strs("redact_patterns", 0, 0, nil)
	return c, o.close(observabilityKeys)
}

var notifyKeys = []string{"command", "on", "timeout_ms"}

func (p *parser) notify(v any, path []string) (Notify, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Notify{}, validation.Aborted
	}
	var c Notify
	c.Command = o.optStr("command", 1)
	if raw, at, present := o.get("on"); present {
		on, st := array(p, raw, at, 0, func(item any, itemPath []string) (string, validation.Status) {
			return p.enum(item, itemPath, notifyEvents)
		})
		o.merge(st)
		c.On = on
	} else {
		c.On = append([]string{}, notifyEvents...)
	}
	c.TimeoutMs = o.integer("timeout_ms", positive, 30*1000)
	return c, o.close(notifyKeys)
}

var gcKeys = []string{"keep", "older_than_days", "artifacts", "auto"}

func (p *parser) gc(v any, path []string) (GC, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return GC{}, validation.Aborted
	}
	var c GC
	c.Keep = o.optInt("keep", nonnegative)
	c.OlderThanDays = o.optNum("older_than_days", nonnegative)
	c.Artifacts = o.optBool("artifacts")
	c.Auto = o.boolean("auto", false)
	return c, o.close(gcKeys)
}

var isolationKeys = []string{"mode", "dir", "setup", "setup_timeout_ms", "keep", "gc"}

func (p *parser) isolation(v any, path []string) (Isolation, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Isolation{}, validation.Aborted
	}
	var c Isolation
	c.Mode = o.enum("mode", isolationModes, "worktree")
	// z.string().min(1).nullable().default(null)
	if raw, _, present := o.get("dir"); present && raw != nil {
		c.Dir = o.optStr("dir", 1)
	}
	c.Setup = o.strs("setup", 0, 1, nil)
	c.SetupTimeoutMs = o.integer("setup_timeout_ms", positive, 30*60*1000)
	c.Keep = o.boolean("keep", true)
	if raw, at, present := o.get("gc"); present {
		gc, st := p.gc(raw, at)
		o.merge(st)
		c.GC = &gc
	}
	return c, o.close(isolationKeys)
}

var priceKeys = []string{"input_per_mtok", "cached_input_per_mtok", "output_per_mtok"}

func (p *parser) price(v any, path []string) (Price, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Price{}, validation.Aborted
	}
	var c Price
	c.InputPerMtok = o.requiredNum("input_per_mtok", nonnegative)
	c.CachedInputPerMtok = o.optNum("cached_input_per_mtok", nonnegative)
	c.OutputPerMtok = o.requiredNum("output_per_mtok", nonnegative)
	return c, o.close(priceKeys)
}

var autopilotKeys = []string{"fix_severity", "max_rounds", "stall_rounds", "max_cost_usd"}

func (p *parser) autopilot(v any, path []string) (Autopilot, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Autopilot{}, validation.Aborted
	}
	var c Autopilot
	c.FixSeverity = o.enum("fix_severity", severities, "major")
	c.MaxRounds = o.integer("max_rounds", nonnegative, 6)
	c.StallRounds = o.integer("stall_rounds", positive, 2)
	// z.number().finite().nonnegative().nullable().default(null)
	if raw, _, present := o.get("max_cost_usd"); present && raw != nil {
		cost := nonnegative
		cost.finite = true
		c.MaxCostUsd = o.optNum("max_cost_usd", cost)
	}
	return c, o.close(autopilotKeys)
}

var agentsKeys = []string{"builder", "planner", "reviewer", "artist", "researcher"}

func (p *parser) agents(v any, path []string) (Agents, validation.Status) {
	o, ok := p.openObject(v, path)
	if !ok {
		return Agents{}, validation.Aborted
	}
	var c Agents
	if raw, at, present := o.get("builder"); present {
		b, st := p.agent(ApplyBuilderDefaults(raw), at)
		o.merge(st)
		c.Builder = b
	} else {
		o.fail(validation.Required(at))
	}
	if raw, at, present := o.get("planner"); present {
		a, st := p.agent(raw, at)
		o.merge(st)
		c.Planner = &a
	}
	// z.preprocess(applyReviewerDefaults, AgentSchema.optional())
	if raw, at, present := o.get("reviewer"); present {
		a, st := p.agent(ApplyReviewerDefaults(raw), at)
		o.merge(st)
		c.Reviewer = &a
	}
	if raw, at, present := o.get("artist"); present {
		a, st := p.agentOf(ApplyBuilderDefaults(raw), at, artistProviders)
		o.merge(st)
		c.Artist = &a
	}
	if raw, at, present := o.get("researcher"); present {
		builder, _, _ := o.get("builder")
		a, st := p.agent(ApplyResearcherDefaults(raw, builder), at)
		o.merge(st)
		c.Researcher = &a
	}
	return c, o.close(agentsKeys)
}

var configKeys = []string{"agents", "gates", "policy", "autopilot", "observability", "notify", "isolation", "pricing"}

// sub parses an optional sub-object whose default is `{}`: absent, it is the
// sub-schema's parse of an empty object.
func sub[T any](o *object, key string, parse func(any, []string) (T, validation.Status)) T {
	raw, at, present := o.get(key)
	if !present {
		raw = map[string]any{}
	}
	v, st := parse(raw, at)
	o.merge(st)
	return v
}

// Parse validates a decoded kalfa.yaml (the value yaml.v3 decodes into an
// `any`) as ConfigSchema.safeParse does. It returns the config with every
// default filled in, or zod's issues in zod's order and a zero Config.
func Parse(raw any) (Config, []validation.Issue) {
	p := &parser{}
	o, ok := p.openObject(raw, nil)
	if !ok {
		return Config{}, p.issues
	}
	var c Config
	if v, at, present := o.get("agents"); present {
		a, st := p.agents(v, at)
		o.merge(st)
		c.Agents = a
	} else {
		o.fail(validation.Required(at))
	}
	if v, at, present := o.get("gates"); present {
		gates, st := array(p, v, at, 0, p.gate)
		o.merge(st)
		c.Gates = gates
	} else {
		c.Gates = []Gate{}
	}
	var parallel float64
	c.Policy = sub(o, "policy", func(v any, at []string) (Policy, validation.Status) {
		policy, par, st := p.policy(v, at)
		parallel = par
		return policy, st
	})
	c.Autopilot = sub(o, "autopilot", p.autopilot)
	c.Observability = sub(o, "observability", p.observability)
	c.Notify = sub(o, "notify", p.notify)
	c.Isolation = sub(o, "isolation", p.isolation)
	c.Pricing = map[string]Price{}
	if v, at, present := o.get("pricing"); present {
		if m, ok := p.openObject(v, at); ok {
			for _, key := range validation.ObjectKeys(m.m) {
				price, st := p.price(m.m[key], validation.Join(at, key))
				m.merge(st)
				c.Pricing[key] = price
			}
			o.merge(m.status)
		} else {
			o.merge(validation.Aborted)
		}
	}
	status := o.close(configKeys)
	if status != validation.Aborted {
		refine(p, c, parallel)
	}
	if len(p.issues) > 0 {
		return Config{}, p.issues
	}
	return c, nil
}

// worktreeGlob is whether a gate's outputs glob stays inside the worktree: a
// relative path with forward slashes, no drive letter and no `..` segment.
func worktreeGlob(glob string) bool {
	if strings.HasPrefix(glob, "/") || strings.Contains(glob, `\`) {
		return false
	}
	if len(glob) >= 2 && glob[1] == ':' && (glob[0] >= 'a' && glob[0] <= 'z' || glob[0] >= 'A' && glob[0] <= 'Z') {
		return false
	}
	return !slices.Contains(strings.Split(glob, "/"), "..")
}

// httpURL is whether a serve block's ready_url starts as an HTTP URL does.
// Only the prefix is checked: the value normally contains {port}, which
// url.Parse rejects as a port.
func httpURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// refine ports ConfigSchema's superRefine. Its issues have no path.
func refine(p *parser, c Config, parallel float64) {
	names := map[string]bool{}
	for _, gate := range c.Gates {
		if names[gate.Name] {
			p.add(validation.Custom(nil, `duplicate gate name "`+gate.Name+`"`))
		}
		names[gate.Name] = true
		for _, glob := range gate.Outputs {
			if !worktreeGlob(glob) {
				p.add(validation.Custom(nil, "gate `"+gate.Name+"`: outputs glob `"+glob+"` must be relative to the worktree, "+
					"with forward slashes and no `..`"))
			}
		}
		// An empty ready_url already has its own issue.
		if s := gate.Serve; s != nil && s.ReadyURL != "" && !httpURL(s.ReadyURL) {
			p.add(validation.Custom(nil, "gate `"+gate.Name+"`: serve.ready_url `"+s.ReadyURL+"` must start with http:// or https://"))
		}
	}
	if c.Policy.Review && c.Agents.Reviewer == nil {
		p.add(validation.Custom(nil, "policy.review is true but agents.reviewer is not configured"))
	}
	if c.Policy.UseCurrentBranch && c.Isolation.Mode == "worktree" {
		p.add(validation.Custom(nil, "policy.use_current_branch needs isolation.mode: none — a worktree runs on its own branch "+
			"and cannot share the one your checkout is on"))
	}
	n := validation.FormatNumber(parallel)
	if parallel > 1 && c.Isolation.Mode != "worktree" {
		p.add(validation.Custom(nil, "policy.parallel: "+n+" needs isolation.mode: worktree — every running task gets "+
			"a worktree of its own, and in place there is only your checkout. Set parallel: 1 or mode: worktree"))
	}
	if parallel > 1 && !c.Policy.CommitPerTask {
		p.add(validation.Custom(nil, "policy.parallel: "+n+" needs policy.commit_per_task: true — a parallel task "+
			"reaches the run branch as its own commit, rebased onto the others"))
	}
	if c.Policy.OnReviewChurn == "land" && !c.Policy.CommitPerTask {
		p.add(validation.Custom(nil, "policy.on_review_churn: land needs policy.commit_per_task: true — a task landed over review "+
			"reaches the run branch as its own commit"))
	}
	for _, source := range c.Observability.RedactPatterns {
		if err := CheckRegExp(source); err != nil {
			p.add(validation.Custom(nil, `observability.redact_patterns: "`+source+`" is not a valid regular expression (`+err.Error()+`)`))
		}
	}
}

// parseWith runs one sub-schema on its own, as `XSchema.safeParse` does.
func parseWith[T any](raw any, parse func(*parser, any, []string) (T, validation.Status)) (T, []validation.Issue) {
	p := &parser{}
	v, _ := parse(p, raw, nil)
	if len(p.issues) > 0 {
		var zero T
		return zero, p.issues
	}
	return v, nil
}

// ParseAgent is AgentSchema.safeParse. It does not apply any role's
// defaults, which only ConfigSchema does, and it refuses provider `command`,
// which only agents.artist accepts.
func ParseAgent(raw any) (Agent, []validation.Issue) { return parseWith(raw, (*parser).agent) }

// ParseGate is GateSchema.safeParse.
func ParseGate(raw any) (Gate, []validation.Issue) { return parseWith(raw, (*parser).gate) }

// ParsePolicy is PolicySchema.safeParse.
func ParsePolicy(raw any) (Policy, []validation.Issue) {
	return parseWith(raw, func(p *parser, v any, path []string) (Policy, validation.Status) {
		c, _, st := p.policy(v, path)
		return c, st
	})
}

// ParseObservability is ObservabilitySchema.safeParse.
func ParseObservability(raw any) (Observability, []validation.Issue) {
	return parseWith(raw, (*parser).observability)
}

// ParseNotify is NotifySchema.safeParse.
func ParseNotify(raw any) (Notify, []validation.Issue) { return parseWith(raw, (*parser).notify) }

// ParseIsolation is IsolationSchema.safeParse.
func ParseIsolation(raw any) (Isolation, []validation.Issue) {
	return parseWith(raw, (*parser).isolation)
}

// ParsePrice is PriceSchema.safeParse.
func ParsePrice(raw any) (Price, []validation.Issue) { return parseWith(raw, (*parser).price) }

// ParseAutopilot is AutopilotSchema.safeParse.
func ParseAutopilot(raw any) (Autopilot, []validation.Issue) {
	return parseWith(raw, (*parser).autopilot)
}
