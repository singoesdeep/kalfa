package config

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// RenderValidate ports the report the `kalfa validate` action in
// src/cli/program.ts writes to stdout once the config and plan have loaded:
// the config section, the plan section, the dependency warnings, the waves
// and the closing "ok". cfgPath and planPath are the paths LoadConfig and
// LoadPlan returned.
func RenderValidate(cfg Config, cfgPath string, p plan.Plan, planPath string) string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s) }

	builder := cfg.Agents.Builder
	w("config  " + cfgPath + "\n")
	w("  builder   " + builder.Provider + modelSuffix(builder.Model) + "\n")
	// Observed in a real run: with acceptEdits the builder made its edit,
	// was denied Bash, and ended with "I need your approval to run
	// node check.mjs" — reported as a successful run, work unverified.
	if builder.Provider == "claude" && builder.PermissionMode == "acceptEdits" && !allowsBash(builder.AllowedTools) {
		w("  warning:  builder uses permission_mode acceptEdits, which auto-approves\n" +
			"            edits but NOT Bash. Unattended, it will stop and ask for approval\n" +
			"            before it can run your tests, and report that as a finished task.\n" +
			"            Use bypassPermissions, or list Bash in allowed_tools.\n")
	}
	if reviewer := cfg.Agents.Reviewer; reviewer != nil {
		w("  reviewer  " + reviewer.Provider + modelSuffix(reviewer.Model) + "\n")
		if sameVendor := SameVendorWarning(cfg); sameVendor != nil {
			w("  warning:  " + sameVendor.Detail + "\n")
			for _, line := range sameVendor.Lines {
				w("            " + line + "\n")
			}
		}
	} else {
		w("  reviewer  (none — review disabled)\n")
	}

	gates := make([]string, 0, len(cfg.Gates))
	for _, g := range cfg.Gates {
		gates = append(gates, g.Name)
	}
	gateList := strings.Join(gates, ", ")
	if gateList == "" {
		gateList = "(none)"
	}
	w("  gates     " + gateList + "\n")

	if n := len(cfg.Policy.ProtectedPaths); n > 0 {
		w("  protected " + strconv.Itoa(n) + " pattern(s) — test changes get flagged\n")
	} else {
		w("  protected (none — a task can rewrite your tests unremarked)\n")
	}
	if len(cfg.Gates) == 0 {
		w("  warning:  no gates configured. Without machine checks, nothing verifies\n" +
			"            the work but the reviewer. Add at least a typecheck and tests.\n")
	}

	if cfg.Observability.Artifacts {
		captured := ""
		if cfg.Observability.CapturePrompts {
			captured = " (prompts captured)"
		}
		w("  evidence  per-attempt artifacts under .kalfa/runs/<run-id>/" + captured + "\n")
	} else {
		w("  evidence  (off — a blocking finding will not be checkable against the diff it was about)\n")
	}

	if cmd := cfg.Notify.Command; cmd != nil && *cmd != "" {
		w("  notify    on " + strings.Join(cfg.Notify.On, ", ") + " — " + sliceUTF16(*cmd, 60) + "\n")
	} else {
		w("  notify    (none — you will have to watch with `kalfa status --watch`)\n")
	}

	auto := cfg.Autopilot
	autoCost := auto.MaxCostUsd
	if autoCost == nil {
		autoCost = cfg.Policy.MaxChainCostUsd
	}
	cost := "null"
	if autoCost != nil {
		cost = validation.FormatNumber(*autoCost)
	}
	w(fmt.Sprintf("  autopilot fix_severity=%s max_rounds=%d stall_rounds=%d max_cost_usd=%s\n",
		auto.FixSeverity, auto.MaxRounds, auto.StallRounds, cost))

	w("\nplan    " + planPath + "\n")
	w("  goal      " + p.Goal + "\n")
	w("  tasks     " + strconv.Itoa(len(p.Tasks)) + ", execution order:\n")
	// The blast radius, printed on the line it belongs to. A dependency is
	// cheap to declare and expensive to be wrong about: a task that blocks
	// takes every transitive dependent with it, real edge or invented one.
	cascade := plan.AnalyseDeps(p).Cascade
	for i, task := range plan.TopoOrder(p) {
		deps := ""
		if len(task.Deps) > 0 {
			deps = "  <- " + strings.Join(task.Deps, ", ")
		}
		blast := ""
		if n := cascade[task.ID]; n > 0 {
			blast = "   [" + strconv.Itoa(n) + " skipped if it blocks]"
		}
		w(fmt.Sprintf("    %2d. %s: %s%s%s\n", i+1, task.ID, task.Title, deps, blast))
	}
	for _, line := range plan.FormatDepWarnings(p, "  ") {
		w(line + "\n")
	}
	// What the dependency graph allows to run at once, and what the config
	// will actually do with it.
	w("\n")
	for _, line := range plan.FormatWaves(p, cfg.Policy.Parallel, "    ") {
		w("  " + line + "\n")
	}
	if cfg.Policy.Parallel > 1 && len(cfg.Isolation.Setup) > 0 {
		w("    each task's worktree runs setup first: " + strings.Join(cfg.Isolation.Setup, " && ") + "\n")
	}
	if cfg.Policy.Parallel > 1 {
		// What keeps N lanes from running N full test suites at once (ADR 0312).
		var heavy []string
		for _, g := range cfg.Gates {
			if g.IsHeavy() {
				heavy = append(heavy, g.Name)
			}
		}
		if len(heavy) > 0 {
			w("    heavy gates take one of " + strconv.Itoa(cfg.Policy.Slots()) + " gate slot(s) (policy.gate_slots): " +
				strings.Join(heavy, ", ") + "\n")
		}
		n := strconv.Itoa(cfg.Policy.Parallel)
		w("    gates and agents get KALFA_LANES=" + n + "; GOMAXPROCS, GOFLAGS -p and VITEST_MAX_WORKERS\n" +
			"    default to logical CPUs / " + n + "\n")
	}
	w("\nok\n")
	return b.String()
}

// modelSuffix is " (<model>)" for a model, as the TypeScript writes it when
// the model is truthy, and nothing otherwise.
func modelSuffix(model *string) string {
	if model == nil || *model == "" {
		return ""
	}
	return " (" + *model + ")"
}

func allowsBash(tools []string) bool {
	for _, t := range tools {
		if strings.HasPrefix(t, "Bash") {
			return true
		}
	}
	return false
}

// sliceUTF16 is JavaScript's s.slice(0, n): the first n UTF-16 code units.
//
// TODO(port): ADR 0159. Like the TypeScript, this can cut a surrogate pair
// in half; the lone surrogate is written as U+FFFD, which is the byte
// sequence Node writes for it too.
func sliceUTF16(s string, n int) string {
	units := utf16.Encode([]rune(s))
	if len(units) <= n {
		return s
	}
	return string(utf16.Decode(units[:n]))
}
