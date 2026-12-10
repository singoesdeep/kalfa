package followup

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The planning half of src/followup/followup.ts: the follow-up plan, the
// findings document and the trend line (ADR 0230, ADR 0231).

// fileOf is a ledger entry's file as the TypeScript tests it: nil and "" are
// both absent.
func fileOf(f plan.LedgerEntry) string {
	if f.File == nil {
		return ""
	}
	return *f.File
}

// optText is an optional string read as x ?? "" (empty when absent), as a
// falsy check treats it.
func optText(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// SourceArea is the area a finding's file belongs to:
// `src/runner/lanes.ts` -> `src/runner`; a root file -> `.`; no file (an
// empty string) -> `(no file)`.
func SourceArea(file string) string {
	if file == "" {
		return "(no file)"
	}
	parts := strings.Split(canonicalPlanPath(file), "/")
	var dirs []string
	for _, d := range parts[:len(parts)-1] {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return "."
	}
	if len(dirs) > 2 {
		dirs = dirs[:2]
	}
	return strings.Join(dirs, "/")
}

// isWord is the JavaScript regexp class \w without the u flag.
func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// isSegment is [\w.-].
func isSegment(c byte) bool {
	return isWord(c) || c == '.' || c == '-'
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// pathMatchAt is PATH_IN_TEXT's body tried at byte p, with JavaScript's
// backtracking order:
//
//	((?:[\w.-]+\/)+[\w.-]*[\w-]\.[A-Za-z0-9]+)(?![\w/])
//
// Each `[\w.-]+\/` repetition must end at a slash, so the repetitions are
// the maximal segment runs before each slash: the greedy + takes all of
// them, then gives one back at a time. After the last slash taken, the
// greedy [\w.-]* puts the `[\w-]\.` pair as far right as it can, then the
// greedy [A-Za-z0-9]+ takes the longest run, and the lookahead decides. It
// returns the end of the first match in that order. Every byte the pattern
// can match is ASCII, so bytes stand in for UTF-16 units.
func pathMatchAt(s string, p int) (int, bool) {
	var groupEnds []int
	for i := p; ; {
		j := i
		for j < len(s) && isSegment(s[j]) {
			j++
		}
		if j == i || j >= len(s) || s[j] != '/' {
			break
		}
		groupEnds = append(groupEnds, j+1)
		i = j + 1
	}
	for k := len(groupEnds) - 1; k >= 0; k-- {
		q := groupEnds[k]
		r := q
		for r < len(s) && isSegment(s[r]) {
			r++
		}
		// s[x] is [\w-], s[x+1] the dot, and at least one alphanumeric
		// follows before r.
		for x := r - 3; x >= q; x-- {
			if !(isWord(s[x]) || s[x] == '-') || s[x+1] != '.' {
				continue
			}
			a := x + 2
			for a < r && isAlnum(s[a]) {
				a++
			}
			for e := a; e > x+2; e-- {
				if e < len(s) && (isWord(s[e]) || s[e] == '/') {
					continue
				}
				return e, true
			}
		}
	}
	return 0, false
}

// pathsInText is text.matchAll(PATH_IN_TEXT) with
//
//	PATH_IN_TEXT = /(?<![\w/:.@-])((?:[\w.-]+\/)+[\w.-]*[\w-]\.[A-Za-z0-9]+)(?![\w/])/g
//
// Go's regexp has no lookaround, so the scan is written out: a match may
// start only where the byte before is not in [\w/:.@-]; after a match the
// scan resumes at its end, after a miss at the next byte.
func pathsInText(text string) []string {
	var out []string
	for p := 0; p < len(text); {
		if p > 0 {
			c := text[p-1]
			if isSegment(c) || c == '/' || c == ':' || c == '@' {
				p++
				continue
			}
		}
		if e, ok := pathMatchAt(text, p); ok {
			out = append(out, text[p:e])
			p = e
			continue
		}
		p++
	}
	return out
}

// adrRecord is ADR_RECORD: a decision record, cited by findings far more
// often than edited by their fix. The paths it is tested on are ASCII, so
// Go's Unicode case folding matches JavaScript's.
var adrRecord = regexp.MustCompile(`(?i)(?:^|/)adr/[0-9]{4}-[^/]+\.md$`)

// mentionedPaths is the repository paths a finding's text names:
// `src/a/b.ts`, `tests/x.test.ts`.
func mentionedPaths(text string) []string {
	var out []string
	for _, m := range pathsInText(text) {
		p := canonicalPlanPath(m)
		if !adrRecord.MatchString(p) {
			out = append(out, p)
		}
	}
	return out
}

var standingInstructions = strings.Join([]string{
	"For every finding listed below:",
	"1. Verify the claim against the code first. A finding can be wrong.",
	"2. If it holds, fix it and add a regression test on the real code path: one that fails before the fix and passes after it, not a test of a helper or a copy of the logic.",
	"3. If it does not hold, reject it with an ADR in docs/adr/ that cites the code showing why.",
	"4. Never weaken or delete an existing assertion.",
	"5. In " + plan.LedgerFile + `, set each handled finding's "status" to "fixed" and its "test" to the regression test (file and test name), or set it to "rejected" and its "adr" to the ADR number. Change no other entry.`,
}, "\n")

// where is ` <file>[:<line>]`, or nothing without a file.
func where(f plan.LedgerEntry) string {
	file := fileOf(f)
	if file == "" {
		return ""
	}
	if f.Line != nil {
		return " " + file + ":" + strconv.Itoa(*f.Line)
	}
	return " " + file
}

func findingLine(f plan.LedgerEntry) string {
	line := "- [" + f.ID + "] " + f.Severity + where(f) + ": " + f.Message
	if s := optText(f.Suggestion); s != "" {
		line += "\n  suggestion: " + s
	}
	return line
}

// splitArea is the A1 chunking: an area over limit findings is split into
// parts of whole files in path order, fileless findings last, each its own
// bucket in ledger order. A part closes before a bucket that would take it
// past limit, so one file larger than limit stays together.
func splitArea(findings []plan.LedgerEntry, limit int) [][]plan.LedgerEntry {
	if len(findings) <= limit {
		return [][]plan.LedgerEntry{findings}
	}

	byFile := map[string][]plan.LedgerEntry{}
	var files []string
	var fileless [][]plan.LedgerEntry
	for _, finding := range findings {
		if fileOf(finding) == "" {
			fileless = append(fileless, []plan.LedgerEntry{finding})
			continue
		}
		file := canonicalPlanPath(fileOf(finding))
		if _, ok := byFile[file]; !ok {
			files = append(files, file)
		}
		byFile[file] = append(byFile[file], finding)
	}

	jsSort(files)
	buckets := make([][]plan.LedgerEntry, 0, len(files)+len(fileless))
	for _, file := range files {
		buckets = append(buckets, byFile[file])
	}
	buckets = append(buckets, fileless...)
	var parts [][]plan.LedgerEntry
	var part []plan.LedgerEntry
	for _, bucket := range buckets {
		if len(part) > 0 && len(part)+len(bucket) > limit {
			parts = append(parts, part)
			part = nil
		}
		part = append(slices.Clip(part), bucket...)
	}
	parts = append(parts, part)
	return parts
}

// areaKey is a key of the TypeScript's groups map: an area name, or
// undefined for fileless findings. `(no file)/a.ts` has the area string
// `(no file)`, which is not the fileless key.
type areaKey struct {
	area     string
	fileless bool
}

func strs(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// BuildFollowupPlan is the follow-up plan in area order, with large areas
// split by file and fileless findings after the source areas. A task
// depends on the latest earlier task listing each of its files. Reopened
// findings go in a final CHALLENGES_TITLE task.
//
// ok is false when nothing is open, where the TypeScript returns undefined.
// A zero maxFindingsPerTask is the default, 6. The plan goes through
// plan.ParsePlan as the TypeScript's goes through PlanSchema.parse; where
// that throws (an empty runID), the error holds the validation issues
// (ADR 0230).
func BuildFollowupPlan(runID string, round int, open []plan.LedgerEntry, ledger []plan.LedgerEntry, maxFindingsPerTask int) (plan.Plan, bool, error) {
	if len(open) == 0 {
		return plan.Plan{}, false, nil
	}
	if maxFindingsPerTask == 0 {
		maxFindingsPerTask = config.DefaultFollowupMaxFindingsPerTask
	}
	roundText := strconv.Itoa(round)

	// Reopened findings challenge a decision, not an area: they get their
	// own final task (SPEC W5) and stay out of the area tasks.
	var reopened []plan.LedgerEntry
	groups := map[areaKey][]plan.LedgerEntry{}
	var areas []areaKey
	for _, f := range open {
		if optText(f.Reopens) != "" {
			reopened = append(reopened, f)
			continue
		}
		key := areaKey{fileless: true}
		if file := fileOf(f); file != "" {
			key = areaKey{area: SourceArea(file)}
		}
		if _, ok := groups[key]; !ok {
			areas = append(areas, key)
		}
		groups[key] = append(groups[key], f)
	}
	// Default sort puts the undefined fileless key after every directory
	// name.
	slices.SortStableFunc(areas, func(a, b areaKey) int {
		switch {
		case a.fileless && b.fileless:
			return 0
		case a.fileless:
			return 1
		case b.fileless:
			return -1
		case jsLess(a.area, b.area):
			return -1
		case jsLess(b.area, a.area):
			return 1
		}
		return 0
	})

	lastWith := map[string]string{}
	filesAndDeps := func(id string, findings []plan.LedgerEntry) (files, deps []string) {
		seen := map[string]bool{}
		files = []string{}
		add := func(p string) {
			if !seen[p] {
				seen[p] = true
				files = append(files, p)
			}
		}
		for _, f := range findings {
			if file := fileOf(f); file != "" {
				add(canonicalPlanPath(file))
			}
			for _, p := range mentionedPaths(f.Message + "\n" + optText(f.Suggestion)) {
				add(p)
			}
		}
		jsSort(files)
		deps = []string{}
		seenDep := map[string]bool{}
		for _, file := range files {
			if dep, ok := lastWith[file]; ok && !seenDep[dep] {
				seenDep[dep] = true
				deps = append(deps, dep)
			}
		}
		for _, file := range files {
			lastWith[file] = id
		}
		return files, deps
	}

	type taskPart struct {
		findings []plan.LedgerEntry
		label    string
		part     string
	}
	var taskParts []taskPart
	for _, area := range areas {
		parts := splitArea(groups[area], maxFindingsPerTask)
		label := area.area
		if area.fileless {
			label = "findings without a file"
		} else if area.area == "." {
			label = "the repository root"
		}
		for index, findings := range parts {
			part := ""
			if len(parts) > 1 {
				part = "part " + strconv.Itoa(index+1) + " of " + strconv.Itoa(len(parts)) + ", "
			}
			taskParts = append(taskParts, taskPart{findings: findings, label: label, part: part})
		}
	}

	tasks := []any{}
	for i, tp := range taskParts {
		id := "F" + roundText + "." + strconv.Itoa(i+1)
		files, deps := filesAndDeps(id, tp.findings)
		count := strconv.Itoa(len(tp.findings))
		details := []string{
			"Follow up " + count + " open review finding(s) from run " + runID + " (round " + roundText + ") in " + tp.label + ". " +
				"Each is recorded in " + plan.LedgerFile + " under its id.",
			"",
			standingInstructions,
			"",
			"Findings:",
		}
		for _, f := range tp.findings {
			details = append(details, findingLine(f))
		}
		tasks = append(tasks, map[string]any{
			"id":      id,
			"title":   "Review findings in " + tp.label + " (" + tp.part + count + ")",
			"details": strings.Join(details, "\n"),
			"deps":    strs(deps),
			"files":   strs(files),
			"acceptance": []any{
				`every finding listed in the details has status "fixed" with a "test", or "rejected" with an "adr", in ` + plan.LedgerFile,
				"a fixed finding has a regression test on the real code path that fails without the fix",
				"no existing assertion weakened or deleted",
			},
		})
	}

	if len(reopened) > 0 {
		id := "F" + roundText + "." + strconv.Itoa(len(tasks)+1)
		files, deps := filesAndDeps(id, reopened)
		// new Map(entries): the last entry with an id wins.
		byID := map[string]plan.LedgerEntry{}
		for _, e := range ledger {
			byID[e.ID] = e
		}
		details := []string{
			strconv.Itoa(len(reopened)) + " open review finding(s) from run " + runID + " (round " + roundText + ") reopen findings an earlier " +
				"round rejected with an ADR: each is in the same file as the rejected one, and within " +
				strconv.Itoa(ReopenLineWindow) + " lines of it or citing its ADR. Each is recorded in " + plan.LedgerFile + " under its id, " +
				`with "reopens" naming the rejected entry.`,
			"",
			"For every finding listed below:",
			"1. Re-examine it against the code and against the ADR that rejected the finding it reopens. Either may be wrong.",
			"2. To reverse the decision: write a new ADR in docs/adr/ that names the record it supersedes, set that " +
				`record's Status to "superseded by NNNN", fix the code with a regression test on the real code path, and ` +
				`set the finding's "status" to "fixed", its "test" to that test and its "adr" to the new ADR number.`,
			`3. To keep the decision: set the finding's "status" to "rejected" and its "adr" to the ADR that stands.`,
			"4. Never weaken or delete an existing assertion.",
			"5. Change no other entry in " + plan.LedgerFile + ".",
			"",
			"Findings:",
		}
		for _, f := range reopened {
			adr := ""
			if earlier, ok := byID[*f.Reopens]; ok && optText(earlier.Adr) != "" {
				adr = ", rejected with ADR " + *earlier.Adr
			}
			details = append(details, findingLine(f)+"\n  reopens: "+*f.Reopens+adr)
		}
		tasks = append(tasks, map[string]any{
			"id":      id,
			"title":   ChallengesTitle,
			"details": strings.Join(details, "\n"),
			"deps":    strs(deps),
			"files":   strs(files),
			"acceptance": []any{
				`every finding listed in the details has status "fixed" with a "test" and a superseding "adr", or "rejected" with an "adr", in ` + plan.LedgerFile,
				"a reversed decision has a superseding ADR that names the record it replaces",
				"no existing assertion weakened or deleted",
			},
		})
	}

	parsed, issues := plan.ParsePlan(map[string]any{
		"version":     1,
		"goal":        "Follow up the " + strconv.Itoa(len(open)) + " open review finding(s) of run " + runID + " (round " + roundText + ").",
		"parentRunId": runID,
		"tasks":       tasks,
	})
	if len(issues) > 0 {
		return plan.Plan{}, false, errors.New(validation.FormatValidationErrors(issues))
	}
	return parsed, true, nil
}

// SeverityTally is severityCounts' Record<Severity, number>.
type SeverityTally struct {
	Blocker int
	Major   int
	Minor   int
}

// SeverityCounts counts findings by severity. A severity outside the three
// is not counted; the ledger schema admits none.
func SeverityCounts(findings []plan.LedgerEntry) SeverityTally {
	var c SeverityTally
	for _, f := range findings {
		switch f.Severity {
		case "blocker":
			c.Blocker++
		case "major":
			c.Major++
		case "minor":
			c.Minor++
		}
	}
	return c
}

func countsLine(c SeverityTally) string {
	return strconv.Itoa(c.Blocker) + " blocker, " + strconv.Itoa(c.Major) + " major, " + strconv.Itoa(c.Minor) + " minor"
}

// RenderFindingsDoc is `docs/review/findings-<runId>.md`: the open findings
// of one run, by task in first-seen order.
func RenderFindingsDoc(runID string, round int, open []plan.LedgerEntry) string {
	lines := []string{
		"# Open review findings: run " + runID,
		"",
		"Round " + strconv.Itoa(round) + ". Written by `kalfa followup` from `" + plan.LedgerFile + "`; the ledger is the record, " +
			"this list is regenerated from it.",
		"",
	}
	if len(open) == 0 {
		lines = append(lines, "No open findings.", "")
		return strings.Join(lines, "\n")
	}
	lines = append(lines, strconv.Itoa(len(open))+" open finding(s): "+countsLine(SeverityCounts(open))+".", "")
	byTask := map[string][]plan.LedgerEntry{}
	var tasks []string
	for _, f := range open {
		if _, ok := byTask[f.Task]; !ok {
			tasks = append(tasks, f.Task)
		}
		byTask[f.Task] = append(byTask[f.Task], f)
	}
	for _, task := range tasks {
		lines = append(lines, "## "+task, "")
		for _, f := range byTask[task] {
			at := ""
			if file := fileOf(f); file != "" {
				at = " `" + strings.TrimPrefix(where(f), " ") + "`"
			}
			lines = append(lines, "- **"+f.Severity+"**"+at+": "+f.Message+" (`"+f.ID+"`)")
			if s := optText(f.Suggestion); s != "" {
				lines = append(lines, "  - suggestion: "+s)
			}
		}
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

// RunCostUsd is what a run cost; ok is false when nothing records it.
//
// <stateDir>/state.json holds the current run, resumes included; an earlier
// run's total survives only as the costUsd of its last run_end journal
// event (cumulative across resumes). See ADR 0011. An unreadable state
// falls back to the journal. A journal that cannot be read, or a JSON null
// line in it, is an error, where the TypeScript throws (ADR 0231). An empty
// stateDir means ".kalfa".
func RunCostUsd(cwd, runID, stateDir string) (float64, bool, error) {
	stateDir = stateDirOr(stateDir)
	if record, err := state.ReadRunRecord(cwd, stateDir); err == nil && record != nil && record.RunID == runID {
		return state.RecordCostUsd(record), true, nil
	}
	events, err := journalEvents(cwd, stateDir)
	if err != nil {
		return 0, false, err
	}
	cost, known := 0.0, false
	for _, event := range events {
		if event == nil {
			// TODO(port): ADR 0224
			return 0, false, nullEventError
		}
		if typ, _ := stringField(event, "type"); typ != "run_end" {
			continue
		}
		if id, ok := stringField(event, "runId"); !ok || id != runID {
			continue
		}
		v, _ := field(event, "costUsd")
		if n, ok := numberOf(v); ok {
			cost, known = n, true
		}
	}
	return cost, known, nil
}

// RoundTrend is one round's findings and cost.
type RoundTrend struct {
	Round int
	// Findings recorded for the round, whatever their status now.
	Findings int
	// Total cost of the round's runs; nil when any run's cost is unknown.
	CostUsd *float64
}

// TrendRun is roundTrend's optional current argument: the run being
// followed up and its round.
type TrendRun struct {
	RunID string
	Round int
}

// RoundTrends is the TypeScript roundTrend: findings and cost per round,
// from the ledger, in round order. The run being followed up (current, nil
// for none) counts in its round even when it left no findings. The error
// is RunCostUsd's.
func RoundTrends(cwd, stateDir string, ledger []plan.LedgerEntry, current *TrendRun) ([]RoundTrend, error) {
	type slot struct {
		findings int
		runs     map[string]bool
	}
	rounds := map[int]*slot{}
	slotFor := func(round int) *slot {
		s, ok := rounds[round]
		if !ok {
			s = &slot{runs: map[string]bool{}}
			rounds[round] = s
		}
		return s
	}
	for _, f := range ledger {
		s := slotFor(f.Round)
		s.findings++
		s.runs[f.RunID] = true
	}
	if current != nil {
		slotFor(current.Round).runs[current.RunID] = true
	}
	keys := make([]int, 0, len(rounds))
	for round := range rounds {
		keys = append(keys, round)
	}
	slices.Sort(keys)
	out := make([]RoundTrend, 0, len(keys))
	for _, round := range keys {
		s := rounds[round]
		runs := make([]string, 0, len(s.runs))
		for run := range s.runs {
			runs = append(runs, run)
		}
		jsSort(runs)
		total, known := 0.0, true
		for _, run := range runs {
			cost, ok, err := RunCostUsd(cwd, run, stateDir)
			if err != nil {
				return nil, err
			}
			if !ok || !known {
				known = false
				continue
			}
			total += cost
		}
		trend := RoundTrend{Round: round, Findings: s.findings}
		if known {
			trend.CostUsd = &total
		}
		out = append(out, trend)
	}
	return out, nil
}

// RenderTrend is `round 1: 45 findings $51.00 · round 2: 22 findings
// $47.00`, with `$?` for an unknown cost.
func RenderTrend(trend []RoundTrend) string {
	parts := make([]string, len(trend))
	for i, t := range trend {
		cost := "$?"
		if t.CostUsd != nil {
			cost = "$" + jsstr.ToFixed(*t.CostUsd, 2)
		}
		parts[i] = "round " + strconv.Itoa(t.Round) + ": " + strconv.Itoa(t.Findings) + " findings " + cost
	}
	return strings.Join(parts, " · ")
}
