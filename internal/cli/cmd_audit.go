package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/audit"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/config/initfiles"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
)

// newAuditCmd is `kalfa audit` (docs/AUDIT.md).
func newAuditCmd(env *Env) *command {
	c := newCommand(env, "audit", "Inspect this project, run its checks in a throwaway worktree, and write a report, a config and findings")
	c.option("--write", "write docs/AUDIT.md, kalfa.audit.yaml and kalfa.findings.json here (and kalfa.yaml when there is none); without it everything goes to .kalfa/audit/<id>/")
	c.option("--setup", "run isolation.setup, or the detected install command, in the worktree first")
	c.option("--timeout <min>", "minutes each command may take").withDefault("20").withParser(parseMinutes)
	c.option("--no-flaky", "do not run passing test commands a second time")
	c.option("--json", "print the result as JSON")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		return auditAction(ctx, env, inv)
	})
	return c
}

// parseMinutes is a finite number above 0, as a float64.
func parseMinutes(value string) (any, error) {
	minutes := jsstr.Number(value)
	if !costPattern.MatchString(value) || math.IsInf(minutes, 0) || !(minutes > 0) {
		return nil, &invalidArgument{"expected a number of minutes above 0"}
	}
	return minutes, nil
}

// auditTimeout is --timeout, which is a string when it is the default. It is
// never 0, which audit.Options takes for no choice, and never overflows.
func auditTimeout(inv *Invocation) (time.Duration, error) {
	value, _ := inv.Value("timeout")
	if text, ok := value.(string); ok {
		parsed, err := parseMinutes(text)
		if err != nil {
			return 0, err
		}
		value = parsed
	}
	minutes, _ := value.(float64)
	nanoseconds := minutes * float64(time.Minute)
	if nanoseconds >= math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return max(time.Duration(nanoseconds), time.Millisecond), nil
}

func auditAction(ctx context.Context, env *Env, inv *Invocation) error {
	timeout, err := auditTimeout(inv)
	if err != nil {
		return err
	}
	ctx, stop := cancelOnInterrupt(ctx, env)
	defer stop()

	progress := env.Stdout
	if inv.Bool("json") {
		progress = env.Stderr
	}
	var totalMemory uint64
	if load := (process.SystemProbe{}).Sample(ctx); load.MemKnown {
		totalMemory = load.TotalMB * 1024 * 1024
	}
	result, err := audit.Run(ctx, audit.Options{
		Cwd:              env.Cwd,
		Write:            inv.Bool("write"),
		Setup:            inv.Bool("setup"),
		Timeout:          timeout,
		Flaky:            inv.Bool("flaky"),
		Now:              time.Now(),
		CodexAvailable:   initfiles.CodexOnPath(env.Cwd),
		Machine:          process.NewMachineGateSlots(auditMachineSlots(env.Cwd)),
		TotalMemoryBytes: totalMemory,
		Progress:         func(line string) { writeString(progress, line+"\n") },
	})
	if err != nil {
		// Such as a worktree that could not be removed (ADR 0359).
		for _, note := range result.Notes {
			writeString(env.Stderr, "note: "+note+"\n")
		}
		var known *audit.Error
		if errors.As(err, &known) {
			return fail(env, known.Message)
		}
		return fail(env, "audit interrupted")
	}
	if inv.Bool("json") {
		text, err := stringifyIndent(result)
		if err != nil {
			return err
		}
		writeString(env.Stdout, text)
		return nil
	}
	writeString(env.Stdout, auditSummary(result, inv.Bool("write"), inv.Bool("setup")))
	return nil
}

// auditMachineSlots is policy.machine_gate_slots of the repository cwd is in,
// or its default when there is no usable config.
func auditMachineSlots(cwd string) int {
	root, err := git.TopLevel(cwd)
	if err != nil {
		return config.DefaultMachineGateSlots
	}
	cfg, _, err := config.LoadConfig(filepath.FromSlash(root), "")
	if err != nil {
		return config.DefaultMachineGateSlots
	}
	return cfg.Policy.MachineSlots()
}

// auditSummary is what a person reads when the audit is done.
func auditSummary(r audit.Result, write, setup bool) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("\naudit %s of commit %s\n", r.ID, r.Commit[:min(len(r.Commit), 7)])
	if len(r.Checks) == 0 {
		line("  no command that checks the project was found")
	}
	needsSetup := false
	for _, check := range r.Checks {
		needsSetup = needsSetup || check.Outcome == audit.OutcomeNeedsSetup
		mark, took, outcome := auditCheck(check, r.Setup)
		line("  %s %s  %s  %s", mark, check.Candidate.Command(), took, outcome)
	}

	line("")
	if r.Setup.Ran && !r.Setup.Ok {
		line("installing the project's dependencies failed; the report has the output")
	}
	commands, files := 0, 0
	for _, s := range r.Skipped {
		// Without a command it is a CI file that could not be used.
		if s.Command == "" {
			files++
		} else {
			commands++
		}
	}
	if commands > 0 {
		line("%s in the CI files not run; the report says which and why", counted(commands, "command", "commands"))
	}
	if files > 0 {
		line("%s could not be used; the report says why", counted(files, "CI file", "CI files"))
	}
	for _, note := range r.Notes {
		line("note: %s", note)
	}
	line("%s", counted(r.NewFindings, "new finding", "new findings"))
	for _, path := range r.Written {
		line("wrote %s", path)
	}

	line("\nNext:")
	if needsSetup && !setup {
		line("  - run it again with `--setup`: some checks need the project's dependencies installed")
	}
	if !write {
		command := "kalfa audit --write"
		if setup {
			command += " --setup"
		}
		line("  - read the report, then run `%s` to put these files in the project", command)
		return b.String()
	}
	created := slices.ContainsFunc(r.Written, func(path string) bool { return filepath.Base(path) == "kalfa.yaml" })
	if created {
		line("  - review kalfa.audit.yaml; kalfa.yaml is a copy of it")
	} else {
		line("  - review kalfa.audit.yaml and copy what you want into your own config, which was left alone")
	}
	line("  - commit the files")
	if len(r.Findings) > 0 {
		line("  - `kalfa plan \"fix what the audit found\"`")
	}
	return b.String()
}

// auditCheck is the mark, the time and the result of a check. The time of one
// that did not really run says nothing (ADR 0356).
func auditCheck(r audit.CheckResult, setup audit.SetupResult) (mark, took, outcome string) {
	took = renderSeconds(float64(r.DurationMs))
	switch r.Outcome {
	case audit.OutcomePassed:
		return "✓", took, "passed"
	case audit.OutcomeTimedOut:
		return "✗", took, "timed out"
	case audit.OutcomeFlaky:
		outcome = "flaky: passed, then failed"
		if len(r.FlakyTests) > 0 {
			outcome += " (" + strings.Join(r.FlakyTests, ", ") + ")"
		}
		return "✗", took, outcome
	case audit.OutcomeMissingTool:
		return "-", "-", "not run: " + r.Tool + " is not installed"
	case audit.OutcomeNeedsSetup:
		if setup.Ran {
			return "-", "-", "needs setup, which failed"
		}
		return "-", "-", "needs setup: the project's dependencies are not installed"
	}
	outcome = "failed"
	if r.ExitCode >= 0 {
		outcome += fmt.Sprintf(" (exit %d)", r.ExitCode)
	}
	return "✗", took, outcome
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
