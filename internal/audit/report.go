package audit

import (
	"fmt"
	"path"
	"strings"
	"unicode"
)

// ReportMarker is the first line of a report. It tells a generated
// docs/AUDIT.md from one a person wrote.
const ReportMarker = "<!-- written by kalfa audit -->"

// The headings of a report, in order.
const (
	HeadingProject     = "## What the project is"
	HeadingChecks      = "## How to build and check it"
	HeadingBroken      = "## What is broken today"
	HeadingConventions = "## Conventions"
	HeadingRisks       = "## Risks"
	HeadingNotRun      = "## What the audit could not run"
)

const (
	noAgentStatement = "No agent has read the code for this section."
	setupHint        = "`kalfa audit --setup`"
	shortCommitChars = 7
)

// ReportInput is what RenderReport needs to know.
type ReportInput struct {
	Project Project
	Results []CheckResult
	Skipped []Skipped
	Setup   SetupResult
	// Commit is the audited commit; "" when unknown.
	Commit string
	// FindingIDs maps a Candidate's Command() to the id of its finding in
	// the ledger. It may be nil.
	FindingIDs map[string]string
}

// RenderReport is the text of docs/AUDIT.md.
func RenderReport(in ReportInput) string {
	title := "# Project audit"
	if in.Commit != "" {
		title += " at " + codeSpan(in.Commit[:min(len(in.Commit), shortCommitChars)])
	}
	blocks := []string{ReportMarker, title}
	for _, section := range []struct {
		heading string
		blocks  []string
	}{
		{HeadingProject, projectBlocks(in.Project)},
		{HeadingChecks, checksBlocks(in)},
		{HeadingBroken, brokenBlocks(in)},
		{HeadingConventions, conventionsBlocks(in.Project)},
		{HeadingRisks, risksBlocks(in)},
		{HeadingNotRun, notRunBlocks(in)},
	} {
		blocks = append(append(blocks, section.heading), section.blocks...)
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

func projectBlocks(p Project) []string {
	languages := []string{}
	for _, l := range p.Languages {
		line := plainText(l.Name) + ": " + codeSpan(l.Manifest)
		if l.PackageManager != "" {
			line += ", with " + plainText(l.PackageManager)
		}
		languages = append(languages, line)
	}
	blocks := []string{"The audit recognised no language from the project's files."}
	if len(languages) > 0 {
		blocks = []string{"Languages:", bullets(languages)}
	}
	if len(p.Workspaces) > 0 {
		blocks = append(blocks, "It is a workspace of several packages, declared in "+codeSpans(p.Workspaces)+".")
	}
	has := []string{}
	for _, part := range []struct {
		name  string
		paths []string
	}{
		{"CI", p.Has.CI},
		{"Formatter configs", p.Has.Formatters},
		{"Linter configs", p.Has.Linters},
		{"Hooks", p.Has.Hooks},
		{"Agent docs", p.Has.AgentDocs},
		{"Docs", p.Has.Docs},
		{"Licence", p.Has.Licences},
	} {
		found := "none found"
		if len(part.paths) > 0 {
			found = codeSpans(part.paths)
		}
		has = append(has, part.name+": "+found)
	}
	return append(blocks, "What it already has:", bullets(has))
}

func checksBlocks(in ReportInput) []string {
	blocks := []string{"The audit found no command that builds or checks the project."}
	if len(in.Results) > 0 {
		rows := []string{
			"| Command | Source | Result | Time | Peak memory | Flaky |",
			"| --- | --- | --- | --- | --- | --- |",
		}
		for _, r := range in.Results {
			rows = append(rows, checkRow(r))
		}
		blocks = []string{strings.Join(rows, "\n")}
	}

	setup := in.Setup
	if len(setup.Commands) == 0 {
		return append(blocks, "The audit found no setup commands.")
	}
	became := "They were not run. " + setupHint + " runs them before the checks."
	if setup.Ran && setup.Ok {
		became = "They ran before the checks and succeeded."
	} else if setup.Ran {
		became = "They ran before the checks, and one failed. Those after it were not run."
	}
	commands := []string{}
	for _, c := range setup.Commands {
		commands = append(commands, codeSpan(c))
	}
	blocks = append(blocks, "Setup commands:", bullets(commands), became)
	if setup.Ran && !setup.Ok {
		blocks = append(blocks, outputBlocks(setup.Tail)...)
	}
	return blocks
}

func checkRow(r CheckResult) string {
	sources := []string{}
	for _, s := range r.Candidate.Sources {
		sources = append(sources, plainText(s.String()))
	}
	result, took, flaky := "not run", "-", "not checked"
	switch r.Outcome {
	case OutcomePassed:
		result = "✓ pass"
	case OutcomeFailed:
		result = "✗ fail"
	case OutcomeTimedOut:
		result = "timed out"
	case OutcomeFlaky:
		result = "flaky"
	}
	peak := uint64(0)
	// The time and memory of a check that stopped on missing dependencies
	// say nothing (ADR 0356).
	if r.Outcome != OutcomeMissingTool && r.Outcome != OutcomeNeedsSetup {
		took, peak = formatDuration(r.DurationMs), r.PeakMemoryBytes
	}
	if r.Outcome == OutcomeFlaky {
		flaky = "yes"
	} else if r.Rerun {
		flaky = "no"
	}
	cells := []string{codeSpan(r.Candidate.Command()), strings.Join(sources, ", "), result, took, formatMemory(peak), flaky}
	for i, cell := range cells {
		// Also inside a code span: GFM finds the cells first.
		cells[i] = strings.ReplaceAll(cell, "|", `\|`)
	}
	return "| " + strings.Join(cells, " | ") + " |"
}

func brokenBlocks(in ReportInput) []string {
	blocks := []string{}
	ran := false
	for _, r := range in.Results {
		ran = ran || r.Outcome == OutcomePassed
		if _, broken := findingBase(r); !broken {
			continue
		}
		command := r.Candidate.Command()
		text := codeSpan(command) + " " + whatHappened(r) + "."
		if id := in.FindingIDs[command]; id != "" {
			text += " Finding: " + codeSpan(id) + "."
		}
		if len(r.FlakyTests) > 0 {
			text += " Changed tests: " + codeSpans(r.FlakyTests) + "."
		}
		blocks = append(append(blocks, text), outputBlocks(r.Tail)...)
	}
	switch {
	case len(blocks) > 0:
		return blocks
	case ran:
		return []string{"Nothing is broken: every check that could be run passed."}
	default:
		return []string{"Nothing is known to be broken, because no check could be run."}
	}
}

func conventionsBlocks(p Project) []string {
	read := append([]string{}, p.Has.AgentDocs...)
	for _, doc := range p.Has.Docs {
		if strings.HasPrefix(path.Base(doc), "CONTRIBUTING") {
			read = append(read, doc)
		}
	}
	conventions := []string{}
	for _, part := range []struct {
		before string
		paths  []string
		after  string
	}{
		{"Read ", read, " before changing anything."},
		{"Format code as configured in ", p.Has.Formatters, "."},
		{"Follow the linter rules in ", p.Has.Linters, "."},
		{"Changes have to pass the pre-commit hooks in ", p.Has.Hooks, "."},
	} {
		if len(part.paths) > 0 {
			conventions = append(conventions, part.before+codeSpans(part.paths)+part.after)
		}
	}
	return []string{
		"This is only what the project's files show. " + noAgentStatement,
		bulletsOr(conventions, "The files show no conventions."),
	}
}

func risksBlocks(in ReportInput) []string {
	risks := []string{}
	flaky := []string{}
	tested := false
	for _, r := range in.Results {
		tested = tested || r.Candidate.Kind == KindTest || r.Candidate.Kind == KindE2E
		if r.Outcome == OutcomeFlaky {
			flaky = append(flaky, "Flaky check: "+codeSpan(r.Candidate.Command())+" passes or fails without a change.")
		}
	}
	if !tested {
		risks = append(risks, "No test command found: nothing shows whether a change breaks the project.")
	}
	if len(in.Project.Has.CI) == 0 {
		risks = append(risks, "No CI found: nothing checks a change after it is pushed.")
	}
	risks = append(risks, flaky...)
	if len(in.Project.Has.Licences) == 0 {
		risks = append(risks, "No licence file found: it is unclear who may use the code.")
	}
	return []string{
		"This is only what was measured or detected. " + noAgentStatement,
		bulletsOr(risks, "None was found this way."),
	}
}

func notRunBlocks(in ReportInput) []string {
	items := []string{}
	for _, r := range in.Results {
		command := codeSpan(r.Candidate.Command())
		switch r.Outcome {
		case OutcomeMissingTool:
			tool := "its program"
			if r.Tool != "" {
				tool = codeSpan(r.Tool)
			}
			items = append(items, command+": "+tool+" is not installed.")
		case OutcomeNeedsSetup:
			reason := "the project's dependencies are not installed. Run " + setupHint + "."
			if in.Setup.Ran {
				reason = "installing the project's dependencies failed. Fix that and run " + setupHint + " again."
			}
			items = append(items, command+": "+reason)
		}
	}
	for _, s := range in.Skipped {
		item := plainText(s.Reason) + " (" + plainText(s.Source.String()) + ")."
		// Without a command it is the CI file that could not be used.
		if s.Command != "" {
			item = codeSpan(s.Command) + ": " + item
		}
		items = append(items, item)
	}
	return []string{bulletsOr(items, "The audit left out no command it found.")}
}

// outputBlocks shows the end of a command's output.
func outputBlocks(tail string) []string {
	tail = cleanOutput(tail)
	if tail == "" {
		return []string{"It printed nothing."}
	}
	fence := strings.Repeat("`", max(3, longestBackticks(tail)+1))
	return []string{"The end of its output:", fence + "text\n" + tail + "\n" + fence}
}

func bullets(items []string) string {
	return "- " + strings.Join(items, "\n- ")
}

func bulletsOr(items []string, none string) string {
	if len(items) == 0 {
		return none
	}
	return bullets(items)
}

// codeSpan is text as a Markdown code span on one line, whatever backticks
// are in it.
func codeSpan(text string) string {
	text = oneLine(text)
	fence := strings.Repeat("`", longestBackticks(text)+1)
	// Markdown strips one space at both ends again.
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") ||
		strings.HasPrefix(text, " ") && strings.HasSuffix(text, " ") {
		text = " " + text + " "
	}
	return fence + text + fence
}

func codeSpans(texts []string) string {
	spans := []string{}
	for _, text := range texts {
		spans = append(spans, codeSpan(text))
	}
	return strings.Join(spans, ", ")
}

func longestBackticks(text string) int {
	longest, run := 0, 0
	for _, r := range text {
		if r != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}

var plainEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "<", `\<`)

// plainText is text on one line, without the characters that would start a
// code span, emphasis or HTML.
func plainText(text string) string {
	return plainEscaper.Replace(oneLine(text))
}

// oneLine makes a space of each line break and other control character.
func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))
}

// cleanOutput is a command's output without colours, control characters and
// blank lines around it.
func cleanOutput(text string) string {
	text = ansiCode.ReplaceAllString(strings.ToValidUTF8(text, "\uFFFD"), "")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
	return strings.TrimRight(strings.TrimLeft(text, "\n"), " \t\n")
}

// formatDuration is a duration for a person: 850 ms, 12.3 s, 4 min 10 s.
func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	if tenths := (ms + 50) / 100; tenths < 600 {
		return fmt.Sprintf("%d.%d s", tenths/10, tenths%10)
	}
	seconds := (ms + 500) / 1000
	if seconds%60 == 0 {
		return fmt.Sprintf("%d min", seconds/60)
	}
	return fmt.Sprintf("%d min %d s", seconds/60, seconds%60)
}

// formatMemory is an amount of memory for a person; 0 is unknown.
func formatMemory(bytes uint64) string {
	const mb = 1 << 20
	if bytes == 0 {
		return "unknown"
	}
	if rounded := (bytes + mb/2) / mb; rounded < 1024 {
		return fmt.Sprintf("%d MB", max(rounded, 1))
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1024*mb))
}
