package audit

import (
	"slices"
	"strings"
	"testing"
)

var reportHeadings = []string{
	"## What the project is",
	"## How to build and check it",
	"## What is broken today",
	"## Conventions",
	"## Risks",
	"## What the audit could not run",
}

// sections renders in, checks what holds for every report and returns the
// text under each heading.
func sections(t *testing.T, in ReportInput) map[string]string {
	t.Helper()
	text := RenderReport(in)
	if text != RenderReport(in) {
		t.Error("the same input gave different bytes")
	}
	if !strings.HasPrefix(text, ReportMarker+"\n\n# ") {
		t.Errorf("start of:\n%s", text)
	}
	got, headings, last := map[string]string{}, []string{}, ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			last = line
			headings = append(headings, line)
			continue
		}
		got[last] += line + "\n"
	}
	equal(t, "headings", headings, reportHeadings)
	return got
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("want %q in:\n%s", part, text)
		}
	}
}

func TestRenderReportEmpty(t *testing.T) {
	got := sections(t, ReportInput{})
	contains(t, got[HeadingProject], "no language", "- CI: none found", "- Licence: none found")
	contains(t, got[HeadingChecks], "no command", "no setup commands")
	contains(t, got[HeadingBroken], "Nothing is known to be broken")
	contains(t, got[HeadingConventions], noAgentStatement, "no conventions")
	contains(t, got[HeadingRisks], noAgentStatement, "No test command found", "No CI found", "No licence file")
	contains(t, got[HeadingNotRun], "left out no command")
}

func TestRenderReportFull(t *testing.T) {
	steady := passed(KindTest, "go test ./...", 12_340, gib*3/2)
	steady.Rerun = true
	steady.Candidate.Sources = []Source{{File: ".github/workflows/ci.yml", Line: 31}, {File: "go.mod", Detail: detailDefault}}
	failed := withOutcome(OutcomeFailed, KindLint, "lint")
	failed.ExitCode, failed.Tail, failed.PeakMemoryBytes = 3, "bad line", 0
	slow := withOutcome(OutcomeTimedOut, KindBuild, "slow")
	slow.DurationMs = 250_000
	flaky := withOutcome(OutcomeFlaky, KindTest, "flaky")
	flaky.ExitCode, flaky.Rerun, flaky.FlakyTests = 1, true, []string{"TestA", "TestB"}
	missing := withOutcome(OutcomeMissingTool, KindLint, "golangci-lint run")
	missing.Tool = "golangci-lint"
	setup := withOutcome(OutcomeNeedsSetup, KindE2E, "npm run e2e")

	in := ReportInput{
		Project: Project{
			Languages:  []Language{{Name: "go", Manifest: "go.mod"}, {Name: "javascript", Manifest: "web/package.json", PackageManager: "pnpm"}},
			Workspaces: []string{"pnpm-workspace.yaml"},
			Has: Existing{
				CI: []string{".github/workflows/ci.yml"}, Formatters: []string{".prettierrc"}, Linters: []string{".golangci.yml"},
				Hooks: []string{".husky"}, AgentDocs: []string{"CLAUDE.md"}, Docs: []string{"CONTRIBUTING.md", "README.md"},
				Licences: []string{"LICENSE"},
			},
		},
		Results: []CheckResult{passed(KindFormat, "fmt", 850, 0), steady, failed, slow, flaky, missing, setup},
		Skipped: []Skipped{
			{Command: "deploy\n  now", Reason: "not recognised as a check", Source: Source{File: ".github/workflows/ci.yml", Line: 40}},
			{Reason: reasonUnparsed, Source: Source{File: ".gitlab-ci.yml"}},
		},
		Setup:      SetupResult{Commands: []string{"pnpm install"}},
		Commit:     "0123456789abcdef",
		FindingIDs: map[string]string{"lint": "audit:failing-check:12345678"},
	}
	got := sections(t, in)
	contains(t, RenderReport(in), "# Project audit at `0123456`\n")
	contains(t, got[HeadingProject], "- go: `go.mod`\n", "- javascript: `web/package.json`, with pnpm\n", "`pnpm-workspace.yaml`",
		"- CI: `.github/workflows/ci.yml`\n", "- Docs: `CONTRIBUTING.md`, `README.md`\n", "- Licence: `LICENSE`\n")

	wantLines(t, got[HeadingChecks],
		"| `fmt` | from Makefile line 3 | ✓ pass | 850 ms | unknown | not checked |",
		"| `go test ./...` | from .github/workflows/ci.yml line 31, language default (go.mod) | ✓ pass | 12.3 s | 1.5 GB | no |",
		"| `lint` | from Makefile line 3 | ✗ fail | 1.0 s | unknown | not checked |",
		"| `slow` | from Makefile line 3 | timed out | 4 min 10 s | 128 MB | not checked |",
		"| `flaky` | from Makefile line 3 | flaky | 1.0 s | 128 MB | yes |",
		"| `golangci-lint run` | from Makefile line 3 | not run | - | unknown | not checked |",
		"| `npm run e2e` | from Makefile line 3 | not run | - | unknown | not checked |",
		"- `pnpm install`",
	)
	contains(t, got[HeadingChecks], "They were not run.")

	contains(t, got[HeadingBroken],
		"`lint` failed with exit code 3. Finding: `audit:failing-check:12345678`.\n\nThe end of its output:\n\n```text\nbad line\n```\n",
		"`slow` timed out after 4 min 10 s.\n\nIt printed nothing.",
		"failed with exit code 1. Changed tests: `TestA`, `TestB`.")
	if strings.Contains(got[HeadingBroken], "go test") || strings.Contains(got[HeadingBroken], "npm run") {
		t.Errorf("not broken:\n%s", got[HeadingBroken])
	}

	contains(t, got[HeadingConventions], noAgentStatement, "Read `CLAUDE.md`, `CONTRIBUTING.md` before", "`.prettierrc`", "`.golangci.yml`", "`.husky`")
	contains(t, got[HeadingRisks], noAgentStatement, "Flaky check: `flaky`")
	if strings.Contains(got[HeadingRisks], "found:") {
		t.Errorf("risks:\n%s", got[HeadingRisks])
	}
	wantLines(t, got[HeadingNotRun],
		"- `golangci-lint run`: `golangci-lint` is not installed.",
		"- `npm run e2e`: the project's dependencies are not installed. Run `kalfa audit --setup`.",
		"- `deploy   now`: not recognised as a check (from .github/workflows/ci.yml line 40).",
		"- the CI file could not be parsed as YAML (from .gitlab-ci.yml).",
	)

	in.Results = in.Results[:2]
	contains(t, sections(t, in)[HeadingBroken], "Nothing is broken")
	in.Setup.Ran, in.Setup.Ok = true, true
	contains(t, sections(t, in)[HeadingChecks], "succeeded")
	in.Results, in.Setup.Ok, in.Setup.Tail = []CheckResult{setup}, false, "no network"
	got = sections(t, in)
	contains(t, got[HeadingChecks], "one failed", "```text\nno network\n```")
	contains(t, got[HeadingNotRun], "dependencies failed", "`kalfa audit --setup`")
}

func TestRenderReportHostileText(t *testing.T) {
	r := withOutcome(OutcomeFailed, KindTest, "echo `date` | tee \"a``b\"\r\n| x `y`")
	r.Candidate.Sources = []Source{{File: "a|b*`c`\n.yml", Line: 2}}
	tail := "one | two\n```\n## Not a heading\n`````\nend"
	r.Tail = "\x1b[1m" + strings.ReplaceAll(tail, "\n", "\r\n") + "\x1b[0m\r\n\r\n"

	text := RenderReport(ReportInput{Results: []CheckResult{r}})
	lines := strings.Split(text, "\n")
	rows := []string{}
	for _, line := range lines {
		if strings.HasPrefix(line, "| ") {
			rows = append(rows, line)
		}
	}
	equal(t, "rows", rows[2:], []string{
		"| ``` echo `date` \\| tee \"a``b\" \\| x `y` ``` | from a\\|b\\*\\`c\\` .yml line 2 | ✗ fail | 1.0 s | 128 MB | not checked |",
	})
	contains(t, text, "\n\n``````text\n"+tail+"\n``````\n\n")
	if slices.Index(lines, HeadingConventions) < slices.Index(lines, "``````") {
		t.Errorf("the output is not closed before the next section:\n%s", text)
	}
}

func TestCodeSpan(t *testing.T) {
	for text, want := range map[string]string{
		"a b":     "`a b`",
		"`a`":     "`` `a` ``",
		"a``b`c":  "```a``b`c```",
		"`":       "`` ` ``",
		" a ":     "`  a  `",
		"a\r\nb":  "`a b`",
		"a\u2028": "`a `",
	} {
		equal(t, text, codeSpan(text), want)
	}
}

func TestFormatDurationAndMemory(t *testing.T) {
	for ms, want := range map[int64]string{
		0: "0 ms", 850: "850 ms", 999: "999 ms", 1000: "1.0 s", 12_345: "12.3 s", 59_949: "59.9 s",
		59_950: "1 min", 60_000: "1 min", 250_000: "4 min 10 s", 119_700: "2 min", 5_400_000: "90 min",
	} {
		equal(t, "duration", formatDuration(ms), want)
	}
	for bytes, want := range map[uint64]string{
		0: "unknown", 1: "1 MB", 300 << 20: "300 MB", gib - 1: "1.0 GB", gib: "1.0 GB", gib * 5 / 2: "2.5 GB",
	} {
		equal(t, "memory", formatMemory(bytes), want)
	}
}
