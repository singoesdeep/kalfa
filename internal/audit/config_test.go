package audit

import (
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/singoesdeep/kalfa/internal/config"
)

const gib = uint64(1) << 30

func passed(kind Kind, run string, durationMs int64, peak uint64) CheckResult {
	return CheckResult{
		Candidate:       Candidate{Kind: kind, Run: run, Sources: []Source{{File: "Makefile", Line: 3}}},
		Outcome:         OutcomePassed,
		DurationMs:      durationMs,
		PeakMemoryBytes: peak,
	}
}

func withOutcome(outcome Outcome, kind Kind, run string) CheckResult {
	r := passed(kind, run, 1000, gib/8)
	r.Outcome = outcome
	return r
}

func parseConfig(t *testing.T, text string) config.Config {
	t.Helper()
	var raw any
	if err := yaml.Unmarshal([]byte(text), &raw); err != nil {
		t.Fatalf("%v in:\n%s", err, text)
	}
	cfg, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("issues %+v in:\n%s", issues, text)
	}
	return cfg
}

// render renders in with each reviewer, checks what holds for every config
// and returns the text and its parsed form.
func render(t *testing.T, in ConfigInput) (string, config.Config) {
	t.Helper()
	var text string
	var cfg config.Config
	for _, codex := range []bool{false, true} {
		in.CodexAvailable = codex
		text = RenderConfig(in)
		if RenderConfig(in) != text {
			t.Error("the same input gave different bytes")
		}
		if !strings.HasPrefix(text, "# Written by `kalfa audit`") {
			t.Errorf("no header:\n%s", text)
		}
		cfg = parseConfig(t, text)
		equal(t, fmt.Sprintf("agents, codex %v", codex), cfg.Agents, parseConfig(t, config.ExampleConfigFor(codex)).Agents)
		for _, g := range cfg.Gates {
			if g.Heavy == nil {
				t.Errorf("gate %s does not say whether it is heavy", g.Name)
			}
		}
	}
	return text, cfg
}

// describeGates renders each gate as `name | run | timeout | heavy`.
func describeGates(cfg config.Config) []string {
	out := []string{}
	for _, g := range cfg.Gates {
		out = append(out, fmt.Sprintf("%s | %s | %d | %t", g.Name, g.Run, g.TimeoutMs, g.IsHeavy()))
	}
	return out
}

func wantLines(t *testing.T, text string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if strings.Count(text, "\n"+line+"\n") != 1 {
			t.Errorf("want the line %q once in:\n%s", line, text)
		}
	}
}

func TestGateTimeout(t *testing.T) {
	for _, tc := range []struct {
		ms   int64
		want int
	}{
		{0, 120_000},
		{39_999, 120_000},
		{40_000, 120_000},
		{40_001, 121_000},
		{40_333, 121_000}, // 120999
		{41_000, 123_000},
		{600_000, 1_800_000},
	} {
		equal(t, fmt.Sprintf("gateTimeout(%d)", tc.ms), gateTimeout(tc.ms), tc.want)
	}
}

func TestIsHeavy(t *testing.T) {
	for _, tc := range []struct {
		ms   int64
		peak uint64
		want bool
	}{
		{0, 0, false},
		{30_000, 0, false},
		{30_001, 0, true},
		{0, gib, false},
		{0, gib + 1, true},
		{30_000, gib, false},
	} {
		equal(t, fmt.Sprintf("isHeavy(%d, %d)", tc.ms, tc.peak), isHeavy(tc.ms, tc.peak), tc.want)
	}
}

func TestParallelFor(t *testing.T) {
	test := func(peak uint64) CheckResult { return passed(KindTest, "t", 1, peak) }
	e2e := func(peak uint64) CheckResult { return passed(KindE2E, "e", 1, peak) }
	missing := withOutcome(OutcomeMissingTool, KindTest, "m")
	missing.PeakMemoryBytes = 0
	for _, tc := range []struct {
		name    string
		results []CheckResult
		total   uint64
		want    int
	}{
		{"a quarter", []CheckResult{test(4 * gib)}, 16 * gib, 2},
		{"over a quarter", []CheckResult{test(4*gib + 1)}, 16 * gib, 1},
		{"a quarter that is not whole", []CheckResult{test(2)}, 7, 1},
		{"the largest counts", []CheckResult{test(gib), test(5 * gib), test(gib)}, 16 * gib, 1},
		{"e2e counts", []CheckResult{test(gib), e2e(5 * gib)}, 16 * gib, 1},
		{"both small", []CheckResult{test(gib), e2e(gib)}, 16 * gib, 2},
		{"a build does not count", []CheckResult{test(gib), passed(KindBuild, "b", 1, 9*gib)}, 16 * gib, 2},
		{"only a build", []CheckResult{passed(KindBuild, "b", 1, gib)}, 16 * gib, 1},
		{"only e2e", []CheckResult{e2e(gib)}, 16 * gib, 1},
		{"needs setup", []CheckResult{withOutcome(OutcomeNeedsSetup, KindTest, "n")}, 16 * gib, 1},
		{"one needs setup", []CheckResult{test(gib), withOutcome(OutcomeNeedsSetup, KindTest, "n")}, 16 * gib, 1},
		{"no results", nil, 16 * gib, 1},
		{"unknown RAM", []CheckResult{test(gib)}, 0, 1},
		{"unknown peak", []CheckResult{test(gib), test(0)}, 16 * gib, 1},
		{"not run", []CheckResult{test(gib), missing}, 16 * gib, 1},
		{"a failing test counts", []CheckResult{test(gib), func() CheckResult {
			r := withOutcome(OutcomeFailed, KindTest, "f")
			r.PeakMemoryBytes = 5 * gib
			return r
		}()}, 16 * gib, 1},
	} {
		equal(t, tc.name, parallelFor(tc.results, tc.total), tc.want)
	}
}

func TestRenderConfigGates(t *testing.T) {
	inDir := passed(KindTest, "npm test", 1500, gib/2)
	inDir.Candidate.Dir = "packages/a b"
	inDir.Candidate.Sources = []Source{{File: "package.json", Line: 7}, {File: "go.mod", Detail: detailDefault}}
	text, cfg := render(t, ConfigInput{
		Project: Project{Install: []string{"npm ci"}},
		Results: []CheckResult{
			passed(KindE2E, "make e2e", 50_000, gib),
			passed(KindTest, "go test ./...", 30_000, gib),
			passed(KindBuild, "go build ./...", 900, gib+1),
			inDir,
			passed(KindTypecheck, "tsc", 30_001, 0),
			passed(KindLint, "go vet ./...", 10, 0),
			passed(KindFormat, "gofmt -l .", 10, 0),
			passed(KindTest, "a test", 10, 1),
		},
		TotalMemoryBytes: 16 * gib,
	})
	equal(t, "gates", describeGates(cfg), []string{
		"format | gofmt -l . | 120000 | false",
		"lint | go vet ./... | 120000 | false",
		"typecheck | tsc | 120000 | true",
		"build | go build ./... | 120000 | true",
		"test | go test ./... | 120000 | false",
		`test-2 | cd "packages/a b" && npm test | 120000 | false`,
		"test-3 | a test | 120000 | false",
		"e2e | make e2e | 150000 | true",
	})
	equal(t, "parallel", cfg.Policy.Parallel, 2)
	equal(t, "setup", cfg.Isolation.Setup, []string{"npm ci"})
	wantLines(t, text,
		"  # from Makefile line 3, took 30.0 s\n  - name: test\n    run: \"go test ./...\"\n    timeout_ms: 120000\n    heavy: false",
		"  # from package.json line 7, language default (go.mod), took 1.5 s",
		"  # from Makefile line 3, took 900 ms",
	)
}

func TestRenderConfigSetup(t *testing.T) {
	_, cfg := render(t, ConfigInput{Project: Project{Install: []string{"npm ci"}}, Setup: []string{"make deps", `echo "a: #"`}})
	equal(t, "setup", cfg.Isolation.Setup, []string{"make deps", `echo "a: #"`})
	_, cfg = render(t, ConfigInput{})
	equal(t, "setup", len(cfg.Isolation.Setup), 0)
}

func TestRenderConfigLeavesOutWhatDidNotPass(t *testing.T) {
	flaky := withOutcome(OutcomeFlaky, KindTest, "go test ./flaky")
	flaky.FlakyTests = []string{"TestA", "TestB"}
	missing := withOutcome(OutcomeMissingTool, KindLint, "golangci-lint run")
	missing.Tool = "golangci-lint"
	left := []CheckResult{
		flaky,
		withOutcome(OutcomeFlaky, KindTest, "make flaky"),
		withOutcome(OutcomeFailed, KindBuild, "make broken"),
		withOutcome(OutcomeFailed, KindBuild, "make unknown"),
		withOutcome(OutcomeTimedOut, KindE2E, "make slow"),
		withOutcome(OutcomeTimedOut, KindE2E, "make slower"),
		missing,
		withOutcome(OutcomeNeedsSetup, KindTest, "npm test"),
	}
	ids := map[string]string{"go test ./flaky": "F1", "make broken": "F2", "make slow": "F3"}
	comments := []string{
		"  # left out, flaky: go test ./flaky (TestA, TestB); fixed by finding F1",
		"  # left out, flaky: make flaky",
		"  # left out, fails today: make broken; fixed by finding F2",
		"  # left out, fails today: make unknown",
		"  # left out, timed out: make slow; fixed by finding F3",
		"  # left out, timed out: make slower",
		"  # not run: golangci-lint run: golangci-lint is not installed",
		"  # not run: npm test: the project's dependencies are not installed; run `kalfa audit --setup`",
	}

	text, cfg := render(t, ConfigInput{
		Results:    append([]CheckResult{passed(KindTest, "go test ./ok", 1, 1)}, left...),
		FindingIDs: ids,
	})
	equal(t, "gates", describeGates(cfg), []string{"test | go test ./ok | 120000 | false"})
	equal(t, "parallel", cfg.Policy.Parallel, 1)
	equal(t, "setup", len(cfg.Isolation.Setup), 0)
	wantLines(t, text, comments...)
	if strings.Index(text, "  - name: test\n") > strings.Index(text, "  # not run: golangci") {
		t.Error("a check that was left out comes before a gate")
	}

	// Nothing passed.
	text, cfg = render(t, ConfigInput{Results: left, FindingIDs: ids, TotalMemoryBytes: 16 * gib})
	equal(t, "gates", describeGates(cfg), []string{})
	wantLines(t, text, append(comments, "gates: []")...)
}

func TestRenderConfigNothingFound(t *testing.T) {
	text, cfg := render(t, ConfigInput{TotalMemoryBytes: 16 * gib})
	equal(t, "gates", describeGates(cfg), []string{})
	equal(t, "parallel", cfg.Policy.Parallel, 1)
	wantLines(t, text, "gates: []")
}

// No command, name or path adds YAML outside its string or comment.
func TestRenderConfigHostileText(t *testing.T) {
	const inject = "\n  - name: evil\n    run: evil\n"
	for _, command := range []string{
		`sh -c "echo 'a' \"b\""`,
		`C:\tools\new.exe \u0041 \`,
		"echo a # b",
		"echo key: value",
		"echo çğış 日本 😀",
		"a" + inject,
		"a\r" + inject,
		"a\u0085  - name: evil",
		"a\u2028  - name: evil",
		"a\u2029  - name: evil",
		"a\x00\x1b\x7f\u0080\ufeff\ufffe\tb",
		"  # parallel: 2\n",
		"  setup: []\n",
	} {
		t.Run(command, func(t *testing.T) {
			ok := passed(KindTest, command, 1, 1)
			ok.Candidate.Sources[0].File = "file" + command
			results := []CheckResult{ok}
			for _, outcome := range []Outcome{OutcomeFlaky, OutcomeFailed, OutcomeTimedOut, OutcomeMissingTool, OutcomeNeedsSetup} {
				r := withOutcome(outcome, KindTest, command)
				r.Tool = command
				r.FlakyTests = []string{command}
				results = append(results, r)
			}
			text, cfg := render(t, ConfigInput{
				Results:          results,
				Setup:            []string{command},
				TotalMemoryBytes: 16 * gib,
				FindingIDs:       map[string]string{command: "F" + command},
			})
			equal(t, "gates", describeGates(cfg), []string{"test | " + command + " | 120000 | false"})
			equal(t, "setup", cfg.Isolation.Setup, []string{command})
			// One of the results needs setup.
			equal(t, "parallel", cfg.Policy.Parallel, 1)
			equal(t, "comments", strings.Count(text, "\n  # left out, ")+strings.Count(text, "\n  # not run: "), 5)
		})
	}
}
