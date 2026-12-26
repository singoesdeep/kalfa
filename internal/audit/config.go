package audit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
)

const (
	minGateTimeoutMs = 120_000
	heavyDurationMs  = 30_000
	heavyMemoryBytes = 1 << 30
)

// ConfigInput is what RenderConfig needs to know.
type ConfigInput struct {
	Project        Project
	Results        []CheckResult
	CodexAvailable bool
	// Setup is isolation.setup; empty for Project.Install.
	Setup []string
	// TotalMemoryBytes is the machine's RAM; 0 when unknown.
	TotalMemoryBytes uint64
	// FindingIDs maps a Candidate's Command() to the id of its finding in
	// the ledger. It may be nil.
	FindingIDs map[string]string
}

const auditConfigHeader = "# Written by `kalfa audit`. Every gate below passed when it was measured.\n" +
	"# Copy this file to kalfa.yaml to use it.\n\n"

// RenderConfig is the text of kalfa.audit.yaml: the `kalfa init` starter
// with the checks that passed as its gates (ADR 0357).
func RenderConfig(in ConfigInput) string {
	setup := in.Setup
	if len(setup) == 0 {
		setup = in.Project.Install
	}
	return auditConfigHeader + config.StarterConfigWith(
		in.CodexAvailable,
		renderGates(in.Results, in.FindingIDs),
		parallelFor(in.Results, in.TotalMemoryBytes),
		setup,
	)
}

// renderGates is the gate list, followed by a comment for each check that is
// not in it.
func renderGates(results []CheckResult, findingIDs map[string]string) string {
	var gates, leftOut strings.Builder
	for _, kind := range KindOrder {
		passed := 0
		for _, r := range results {
			if r.Candidate.Kind != kind {
				continue
			}
			if r.Outcome != OutcomePassed {
				writeComment(&leftOut, leftOutReason(r, findingIDs[r.Candidate.Command()]))
				continue
			}
			passed++
			name := string(kind)
			if passed > 1 {
				name += "-" + strconv.Itoa(passed)
			}
			writeComment(&gates, gateOrigin(r))
			fmt.Fprintf(&gates, "  - name: %s\n    run: %s\n    timeout_ms: %d\n    heavy: %t\n",
				name, config.YAMLString(r.Candidate.Command()), gateTimeout(r.DurationMs), isHeavy(r.DurationMs, r.PeakMemoryBytes))
		}
	}
	return gates.String() + leftOut.String()
}

// writeComment writes text as one comment line, whatever is in it.
func writeComment(b *strings.Builder, text string) {
	b.WriteString("  # ")
	b.WriteString(strings.Map(func(r rune) rune {
		if config.YAMLUnsafe(r) {
			return ' '
		}
		return r
	}, text))
	b.WriteByte('\n')
}

// gateOrigin says where a gate's command came from and how long it took.
func gateOrigin(r CheckResult) string {
	parts := []string{}
	for _, s := range r.Candidate.Sources {
		parts = append(parts, s.String())
	}
	took := fmt.Sprintf("took %d ms", r.DurationMs)
	if r.DurationMs >= 1000 {
		took = fmt.Sprintf("took %.1f s", float64(r.DurationMs)/1000)
	}
	return strings.Join(append(parts, took), ", ")
}

// leftOutReason says why a check that did not pass is not a gate.
func leftOutReason(r CheckResult, findingID string) string {
	command := r.Candidate.Command()
	fixedBy := ""
	if findingID != "" {
		fixedBy = "; fixed by finding " + findingID
	}
	switch r.Outcome {
	case OutcomeFlaky:
		tests := ""
		if len(r.FlakyTests) > 0 {
			tests = " (" + strings.Join(r.FlakyTests, ", ") + ")"
		}
		return "left out, flaky: " + command + tests + fixedBy
	case OutcomeTimedOut:
		return "left out, timed out: " + command + fixedBy
	case OutcomeMissingTool:
		tool := r.Tool
		if tool == "" {
			tool = "its program"
		}
		return "not run: " + command + ": " + tool + " is not installed"
	case OutcomeNeedsSetup:
		return "not run: " + command + ": the project's dependencies are not installed; run `kalfa audit --setup`"
	default:
		return "left out, fails today: " + command + fixedBy
	}
}

// gateTimeout is a gate's timeout_ms: three times the measured time, rounded
// up to a whole second, and at least two minutes.
func gateTimeout(durationMs int64) int {
	seconds := (3*durationMs + 999) / 1000
	return int(max(seconds*1000, minGateTimeoutMs))
}

// isHeavy is whether a gate takes a gate slot. Unknown memory (0) does not
// make it heavy.
func isHeavy(durationMs int64, peak uint64) bool {
	return durationMs > heavyDurationMs || peak > heavyMemoryBytes
}

// parallelFor is policy.parallel: 2 when every test and e2e command is known
// to need at most a quarter of RAM and there is a test command, otherwise 1.
// One that was not run, or not with its dependencies, counts as unknown.
func parallelFor(results []CheckResult, totalMemory uint64) int {
	if totalMemory == 0 {
		return 1
	}
	measured := false
	for _, r := range results {
		if !slices.Contains([]Kind{KindTest, KindE2E}, r.Candidate.Kind) {
			continue
		}
		if r.Outcome == OutcomeNeedsSetup || r.PeakMemoryBytes == 0 || r.PeakMemoryBytes > totalMemory/4 {
			return 1
		}
		measured = measured || r.Candidate.Kind == KindTest
	}
	if !measured {
		return 1
	}
	return 2
}
