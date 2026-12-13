package followup

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The collecting half of src/followup/followup.ts: reading a run's findings
// from its artifacts and merging them into the ledger. `kalfa followup`
// itself is followup.go; the plan it writes and the findings document are
// plan.go.
//
// Nothing here creates anything under .kalfa/: a mistyped --run-id must not
// leave an empty run behind.

// PlanFile is the plan file followup writes at the repository root.
const PlanFile = "kalfa.plan.json"

// ReviewDir holds the findings documents followup writes.
var ReviewDir = filepath.Join("docs", "review")

var severities = []string{"blocker", "major", "minor"}

// FollowupOptions are the options of `kalfa followup`. A zero value means
// the TypeScript option is absent (ADR 0223).
type FollowupOptions struct {
	Cwd string
	// Defaults to the run in .kalfa/state.json, else the newest run directory.
	RunID string
	// Overwrite an existing kalfa.plan.json.
	Force    bool
	StateDir string
	// Checkout that owns the run state and artifacts. Defaults to Cwd.
	StateCwd string
	// Explicit round when a caller tracks rounds independently of the ledger.
	Round int
	// Select the open entries to plan. The default is this run's open findings.
	SelectOpen func(entry plan.LedgerEntry) bool
	// policy.max_followup_rounds: the last round followup will plan. Default 3.
	MaxFollowupRounds int
	// policy.followup_max_findings_per_task: the target size for area tasks.
	// Default 6.
	MaxFindingsPerTask int
	// Tasks the run left blocked or skipped, planned again ahead of the
	// findings tasks (ADR 0322). Only autopilot sets it.
	Retry []RetryTask
	Write func(text string)
}

// DefaultMaxFollowupRounds is DEFAULT_MAX_FOLLOWUP_ROUNDS.
const DefaultMaxFollowupRounds = 3

// Policy is the repository's follow-up settings.
type Policy struct {
	MaxFollowupRounds  int
	MaxFindingsPerTask int
}

// PolicyFor is the repository's follow-up settings. Without a config file it
// is the defaults; an invalid config is an error. An empty configPath means
// none was named.
func PolicyFor(cwd, configPath string) (Policy, error) {
	if !exists(config.FindConfigPath(cwd, configPath)) {
		return Policy{
			MaxFollowupRounds:  DefaultMaxFollowupRounds,
			MaxFindingsPerTask: config.DefaultFollowupMaxFindingsPerTask,
		}, nil
	}
	cfg, _, err := config.LoadConfig(cwd, configPath)
	if err != nil {
		return Policy{}, err
	}
	return Policy{
		MaxFollowupRounds:  cfg.Policy.MaxFollowupRounds,
		MaxFindingsPerTask: cfg.Policy.FollowupMaxFindingsPerTask,
	}, nil
}

// MaxFollowupRoundsFor is PolicyFor(cwd, configPath).MaxFollowupRounds.
func MaxFollowupRoundsFor(cwd, configPath string) (int, error) {
	policy, err := PolicyFor(cwd, configPath)
	if err != nil {
		return 0, err
	}
	return policy.MaxFollowupRounds, nil
}

// ChallengesTitle is the title of the final plan task that holds reopened
// findings (SPEC W5).
const ChallengesTitle = "Challenges to earlier decisions"

// CollectedFinding is one finding read from a run's artifacts: a ledger
// entry without a round, with its attempt always set.
type CollectedFinding struct {
	ID       string
	RunID    string
	Task     string
	Attempt  int
	Severity string
	File     *string
	Line     *int
	Message  string
	// nil when the reviewer gave none or only white space.
	Suggestion       *string
	Status           plan.FindingStatus
	LandedOverReview bool
}

// RunFindings is a run's findings, read from its artifacts and ready for
// the ledger.
type RunFindings struct {
	RunID string
	// Every task id the run left evidence for, in JavaScript's sort order.
	Tasks []string
	// Ledger entries without a round, in task then finding order.
	Findings []CollectedFinding
	// The ADR renumber map each collected attempt's text was rewritten
	// through, by task and then attempt. Only attempts with a non-empty map
	// are present; nil when none has one.
	Renumbered map[string]map[int][]adr.AdrRenumbering
	// By collected id: the path the collector before F2.5 recorded for a
	// finding whose stored path it misread (`.//src/a.ts` as `/src/a.ts`).
	// Only findings whose two readings differ are present; nil when none.
	LegacyFiles map[string]string
}

func stateDirOr(stateDir string) string {
	if stateDir == "" {
		return state.StateDir
	}
	return stateDir
}

func runsDir(cwd, stateDir string) string {
	return filepath.Join(cwd, stateDir, "runs")
}

// exists is existsSync.
func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// isDir is statSync(p).isDirectory(), false on any error.
func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// parseJSON is JSON.parse: plain values (map[string]any, []any, string,
// bool, nil, json.Number). An error carries encoding/json's message.
func parseJSON(text []byte) (any, error) {
	var raw json.RawMessage
	if err := json.Unmarshal(text, &raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// readJSON is the TypeScript readJson: the parsed file, or nil (undefined)
// on any failure.
func readJSON(p string) any {
	text, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	v, err := parseJSON(text)
	if err != nil {
		return nil
	}
	return v
}

// numberOf is a parsed JSON value read as a JavaScript number: a value
// past float64's range is ±Infinity, as JSON.parse reads it.
func numberOf(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

// field is obj[key] for a parsed JSON value: undefined (nil, false) unless
// v is an object holding key. Arrays and primitives have none of the keys
// read here.
func field(v any, key string) (any, bool) {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	val, ok := obj[key]
	return val, ok
}

// jsLess is JavaScript's default sort comparison: UTF-16 code unit order.
func jsLess(a, b string) bool {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func jsSort(s []string) {
	slices.SortFunc(s, func(a, b string) int {
		switch {
		case jsLess(a, b):
			return -1
		case jsLess(b, a):
			return 1
		}
		return 0
	})
}

// readDirNames is readdirSync(dir): the entry names, or the error.
func readDirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

// DefaultRunID is the run followup acts on when none is named: the run in
// <stateDir>/state.json, else the newest run directory. ok is false when
// there is neither. A state file that cannot be read is an error, as
// defaultRunId throws (ADR 0223). An empty stateDir means ".kalfa".
func DefaultRunID(cwd, stateDir string) (string, bool, error) {
	stateDir = stateDirOr(stateDir)
	record, err := state.ReadRunRecord(cwd, stateDir)
	if err != nil {
		return "", false, err
	}
	if record != nil && record.RunID != "" {
		return record.RunID, true, nil
	}
	dir := runsDir(cwd, stateDir)
	if !isDir(dir) {
		return "", false, nil
	}
	names, err := readDirNames(dir)
	if err != nil {
		return "", false, err
	}
	var runs []string
	for _, name := range names {
		if isDir(filepath.Join(dir, name)) {
			runs = append(runs, name)
		}
	}
	if len(runs) == 0 {
		return "", false, nil
	}
	// Run ids are clock-derived and sort by time.
	jsSort(runs)
	return runs[len(runs)-1], true, nil
}

var digitsOnly = regexp.MustCompile(`^[0-9]+$`)

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// attemptsOf is the attempt numbers with a directory, highest first. A name
// is read as Number(name); one past Number.MAX_SAFE_INTEGER is skipped
// (ADR 0225).
func attemptsOf(taskDir string) ([]int, error) {
	names, err := readDirNames(taskDir)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, name := range names {
		if !digitsOnly.MatchString(name) || !isDir(filepath.Join(taskDir, name)) {
			continue
		}
		f, err := strconv.ParseFloat(name, 64)
		if err != nil || f > maxSafeInteger {
			continue
		}
		out = append(out, int(f))
	}
	slices.SortFunc(out, func(a, b int) int { return b - a })
	return out, nil
}

// nullEventError is the TypeError V8 throws for event['type'] when a
// journal line is JSON null.
// TODO(port): ADR 0224
var nullEventError = errors.New("Cannot read properties of null (reading 'type')")

// journalEvents is each line of <stateDir>/journal.jsonl that parses, in
// order, a JSON null line included as nil; nil when there is no journal.
// Each caller fails on a nil event where the TypeScript reads its type
// (ADR 0224).
func journalEvents(cwd, stateDir string) ([]any, error) {
	journal := filepath.Join(cwd, stateDir, "journal.jsonl")
	if !exists(journal) {
		return nil, nil
	}
	text, err := os.ReadFile(journal)
	if err != nil {
		return nil, err
	}
	var events []any
	for _, line := range strings.Split(string(text), "\n") {
		if jsstr.Trim(line) == "" {
			continue
		}
		event, err := parseJSON([]byte(line))
		if err != nil {
			continue
		}
		events = append(events, event)
	}
	return events, nil
}

func stringField(v any, key string) (string, bool) {
	val, _ := field(v, key)
	s, ok := val.(string)
	return s, ok
}

// RenumberMapFor is the renumber map recorded for a task at or after
// fromAttempt.
//
// Findings are written at review, before the attempt lands; the renumbering
// happens at landing. The journal's adrs_renumbered event is the record
// (ADR 0001), and decision.json carries the same map when artifacts are on.
// Both are read, so either one alone is enough. An empty stateDir means
// ".kalfa". A journal that cannot be read is an error.
func RenumberMapFor(cwd, runID, taskID string, fromAttempt int, stateDir string) ([]adr.AdrRenumbering, error) {
	stateDir = stateDirOr(stateDir)
	pairs := []adr.AdrRenumbering{}
	add := func(value any) {
		arr, ok := value.([]any)
		if !ok {
			return
		}
		for _, pair := range arr {
			from, okFrom := stringField(pair, "from")
			to, okTo := stringField(pair, "to")
			if okFrom && okTo {
				pairs = append(pairs, adr.AdrRenumbering{From: from, To: to})
			}
		}
	}

	events, err := journalEvents(cwd, stateDir)
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		if event == nil {
			// TODO(port): ADR 0224
			return nil, nullEventError
		}
		if t, _ := stringField(event, "type"); t != "adrs_renumbered" {
			continue
		}
		if r, ok := stringField(event, "runId"); !ok || r != runID {
			continue
		}
		if id, ok := stringField(event, "taskId"); !ok || id != taskID {
			continue
		}
		attempt, _ := field(event, "attempt")
		if n, ok := numberOf(attempt); ok && n < float64(fromAttempt) {
			continue
		}
		renumbered, _ := field(event, "renumbered")
		add(renumbered)
	}

	taskDir := filepath.Join(runsDir(cwd, stateDir), runID, "artifacts", taskID)
	if isDir(taskDir) {
		attempts, err := attemptsOf(taskDir)
		if err != nil {
			return nil, err
		}
		slices.Reverse(attempts)
		for _, attempt := range attempts {
			if attempt < fromAttempt {
				continue
			}
			decision := readJSON(filepath.Join(taskDir, strconv.Itoa(attempt), "decision.json"))
			value, _ := field(decision, "adrsRenumbered")
			add(value)
		}
	}

	seen := map[adr.AdrRenumbering]bool{}
	out := []adr.AdrRenumbering{}
	for _, p := range pairs {
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

// ReadRunFindings reads each task's latest review, plus earlier blockers if
// it landed over review.
//
// Findings git refuted (check.status "unsupported") are dropped: the
// reviewer claimed a change the diff does not contain. The <n> in each id is
// the finding's 1-based position in the stored list, refuted ones included,
// so ids never shift.
//
// It is an error, naming the artifact, when a task's latest
// review.findings.json cannot be read, does not parse, or holds no findings
// list. An empty stateDir means ".kalfa".
func ReadRunFindings(cwd, runID, stateDir string) (RunFindings, error) {
	stateDir = stateDirOr(stateDir)
	artifacts := filepath.Join(runsDir(cwd, stateDir), runID, "artifacts")
	// The current state matters only when it is this run. When it cannot be
	// read, the run's own archived copy still can; only when neither answers
	// is the current state's error the reason to stop (ADR 0082).
	current, currentError := state.ReadRunRecord(cwd, stateDir)
	var record *state.RunRecord
	if currentError == nil && current != nil && current.RunID == runID {
		record = current
	}
	if record == nil {
		record = state.ReadAncestorState(cwd, runID, stateDir)
		// An archive is a snapshot. A restored run can go on and land tasks
		// over review after it, and the snapshot would silently drop their
		// earlier blockers (ADR 0092).
		if record != nil {
			missed, found, err := unrecordedLanding(cwd, record, stateDir)
			if err != nil {
				return RunFindings{}, err
			}
			if found {
				archive := stateDir + "/runs/" + runID + "/state.json"
				why := ""
				if currentError != nil {
					why = stateDir + "/state.json cannot be read (" + currentError.Error() + ") and "
				}
				return RunFindings{}, errors.New(why + archive + " predates the run's own journal: task " + missed.taskID +
					" landed over review after " + validation.FormatNumber(missed.attempts) +
					" attempts, which the archive does not record. Restore " + stateDir + "/state.json for run " + runID + ".")
			}
		}
	}
	if record == nil && currentError != nil {
		return RunFindings{}, currentError
	}

	var artifactTasks []string
	if isDir(artifacts) {
		names, err := readDirNames(artifacts)
		if err != nil {
			return RunFindings{}, err
		}
		for _, name := range names {
			if isDir(filepath.Join(artifacts, name)) {
				artifactTasks = append(artifactTasks, name)
			}
		}
	}
	landings := map[string]*state.LandedOverReview{}
	if record != nil {
		for _, task := range record.Tasks.Values() {
			if task.Status == "done" && task.LandedOverReview != nil {
				landings[state.Safe(task.ID)] = task.LandedOverReview
			}
		}
	}
	seenTask := map[string]bool{}
	tasks := []string{}
	addTask := func(name string) {
		if !seenTask[name] {
			seenTask[name] = true
			tasks = append(tasks, name)
		}
	}
	for _, name := range artifactTasks {
		addTask(name)
	}
	for name := range landings {
		addTask(name)
	}
	jsSort(tasks)

	findings := []CollectedFinding{}
	renumbered := map[string]map[int][]adr.AdrRenumbering{}
	legacyFiles := map[string]string{}
	for _, task := range tasks {
		taskDir := filepath.Join(artifacts, task)
		landed := landings[task]
		var latest int
		if landed != nil {
			latest = landed.Attempts
		} else {
			attempts, err := attemptsOf(taskDir)
			if err != nil {
				return RunFindings{}, err
			}
			found := false
			for _, a := range attempts {
				if exists(filepath.Join(taskDir, strconv.Itoa(a), "review.findings.json")) {
					latest, found = a, true
					break
				}
			}
			if !found {
				continue
			}
		}

		attempts := []int{latest}
		if landed != nil {
			attempts = []int{}
			for a := 1; a <= latest; a++ {
				attempts = append(attempts, a)
			}
		}
		for _, attempt := range attempts {
			stored, err := readReviewFindings(filepath.Join(taskDir, strconv.Itoa(attempt), "review.findings.json"), stateDir, runID, task, attempt)
			if err != nil {
				return RunFindings{}, err
			}
			mapping, err := RenumberMapFor(cwd, runID, task, attempt, stateDir)
			if err != nil {
				return RunFindings{}, err
			}
			if len(mapping) > 0 {
				if renumbered[task] == nil {
					renumbered[task] = map[int][]adr.AdrRenumbering{}
				}
				renumbered[task][attempt] = mapping
			}
			rewrite := func(text string) string {
				if len(mapping) > 0 {
					return adr.ApplyAdrRenumbering(text, mapping)
				}
				return text
			}
			for index, finding := range stored {
				switch finding.(type) {
				case map[string]any, []any:
				default:
					// null and primitives are not findings.
					continue
				}
				check, _ := field(finding, "check")
				if status, _ := stringField(check, "status"); status == "unsupported" {
					continue
				}
				severity := "major"
				if s, ok := stringField(finding, "severity"); ok && slices.Contains(severities, s) {
					severity = s
				}
				blocking := false
				if landed != nil {
					if threshold, ok := config.SeverityRank[landed.BlockingSeverity]; ok {
						blocking = config.SeverityRank[severity] >= threshold
					}
				}
				if attempt != latest && !blocking {
					continue
				}
				rawFile, fileIsString := stringField(finding, "file")
				var file *string
				if fileIsString && jsstr.Trim(rawFile) != "" {
					if normalized := normalizePath(rawFile); normalized != "" {
						file = &normalized
					}
				}
				var line *int
				if lv, ok := field(finding, "line"); ok {
					// A line past Number.MAX_SAFE_INTEGER is dropped (ADR 0225).
					if n, ok := numberOf(lv); ok && !math.IsInf(n, 0) && n == math.Trunc(n) && math.Abs(n) <= maxSafeInteger {
						l := int(n)
						line = &l
					}
				}
				var suggestion *string
				if s, ok := stringField(finding, "suggestion"); ok && jsstr.Trim(s) != "" {
					if rewritten := rewrite(s); rewritten != "" {
						suggestion = &rewritten
					}
				}
				position := strconv.Itoa(index + 1)
				if attempt != latest {
					position = "a" + strconv.Itoa(attempt) + ":" + position
				}
				id := runID + ":" + task + ":" + position
				if file != nil && fileIsString {
					if legacy := legacyCollectorPath(rawFile); legacy != "" && legacy != *file {
						legacyFiles[id] = legacy
					}
				}
				summary, _ := stringField(finding, "summary")
				findings = append(findings, CollectedFinding{
					ID:               id,
					RunID:            runID,
					Task:             task,
					Attempt:          attempt,
					Severity:         severity,
					File:             file,
					Line:             line,
					Message:          rewrite(summary),
					Suggestion:       suggestion,
					Status:           plan.FindingOpen,
					LandedOverReview: blocking,
				})
			}
		}
	}
	out := RunFindings{RunID: runID, Tasks: tasks, Findings: findings}
	if len(renumbered) > 0 {
		out.Renumbered = renumbered
	}
	if len(legacyFiles) > 0 {
		out.LegacyFiles = legacyFiles
	}
	return out, nil
}

type landing struct {
	taskID   string
	attempts float64
}

// unrecordedLanding is a landing over review that the run's journal records
// and record does not.
//
// The runner journals task_landed_over_review when it stores the landing in
// state, and a landed task is never run again, so a record without a landing
// the journal holds is older than the run. Returns the first one found.
func unrecordedLanding(cwd string, record *state.RunRecord, stateDir string) (landing, bool, error) {
	events, err := journalEvents(cwd, stateDir)
	if err != nil {
		return landing{}, false, err
	}
	for _, event := range events {
		if event == nil {
			// TODO(port): ADR 0224
			return landing{}, false, nullEventError
		}
		if t, _ := stringField(event, "type"); t != "task_landed_over_review" {
			continue
		}
		if r, ok := stringField(event, "runId"); !ok || r != record.RunID {
			continue
		}
		taskID, ok := stringField(event, "taskId")
		if !ok {
			continue
		}
		attempts := 0.0
		if v, _ := field(event, "attempts"); v != nil {
			if n, ok := numberOf(v); ok {
				attempts = n
			}
		}
		task, ok := record.Tasks.Get(taskID)
		if !ok || task.Status != "done" || task.LandedOverReview == nil ||
			float64(task.LandedOverReview.Attempts) < attempts {
			return landing{taskID: taskID, attempts: attempts}, true, nil
		}
	}
	return landing{}, false, nil
}

// readReviewFindings reads a task's latest review, the record of what it was
// told. If it cannot be read, or does not hold a findings list, followup
// cannot tell "no findings" from "lost findings", so it stops instead of
// guessing. The text after each message's prefix is Go's, not Node's
// (ADR 0225).
func readReviewFindings(p, stateDir, runID, task string, attempt int) ([]any, error) {
	rel := stateDir + "/runs/" + runID + "/artifacts/" + task + "/" + strconv.Itoa(attempt) + "/review.findings.json"
	text, err := os.ReadFile(p)
	if err != nil {
		return nil, errors.New("cannot read " + rel + ": " + err.Error())
	}
	stored, err := parseJSON(text)
	if err != nil {
		return nil, errors.New(rel + " is not valid JSON: " + err.Error())
	}
	list, ok := field(stored, "findings")
	arr, isArr := list.([]any)
	if !ok || !isArr {
		return nil, errors.New(rel + ` has no "findings" list`)
	}
	return arr, nil
}

var leadingDotSlashes = regexp.MustCompile(`^(?:\./+)+`)

// normalizePath strips every leading `./` with the slashes after it:
// stripping one `./` alone would turn `.//src/a.ts` into the absolute
// `/src/a.ts`.
func normalizePath(p string) string {
	slashed := strings.ReplaceAll(jsstr.Trim(p), `\`, "/")
	return leadingDotSlashes.ReplaceAllString(slashed, "")
}

// legacyCollectorPath is how the collector before F2.5 read a stored path:
// it stripped a single leading `./`, which turned `.//src/a.ts` into the
// absolute `/src/a.ts`.
func legacyCollectorPath(p string) string {
	slashed := strings.ReplaceAll(jsstr.Trim(p), `\`, "/")
	return strings.TrimPrefix(slashed, "./")
}

// canonicalPlanPath is the plan's identity for a repository path (ADR
// 0075): posix.normalize of the slash-converted path, its leading dot
// segments intact.
func canonicalPlanPath(p string) string {
	return posixNormalize(strings.ReplaceAll(jsstr.Trim(p), `\`, "/"))
}

// posixNormalize is Node's path.posix.normalize: path.Clean, except that a
// trailing slash is kept.
func posixNormalize(p string) string {
	if p == "" {
		return "."
	}
	cleaned := path.Clean(p)
	if strings.HasSuffix(p, "/") && cleaned != "/" {
		if cleaned == "." {
			return "./"
		}
		return cleaned + "/"
	}
	return cleaned
}

var idTailPattern = regexp.MustCompile(`^(?:a([0-9]+):)?([0-9]+)$`)

type tail struct {
	// hasAttempt is false when the id has no attempt segment.
	hasAttempt bool
	attempt    float64
	position   string
}

// idTail is the attempt segment, if any, and the position of
// `<run>:<task>:<n>` or `<run>:<task>:a<attempt>:<n>`. Parsed after the
// entry's own run and task, so a task id such as `a2` is never read as an
// attempt.
func idTail(id, runID, task string) (tail, bool) {
	prefix := runID + ":" + task + ":"
	if !strings.HasPrefix(id, prefix) {
		return tail{}, false
	}
	m := idTailPattern.FindStringSubmatch(id[len(prefix):])
	if m == nil {
		return tail{}, false
	}
	t := tail{position: m[2]}
	if m[1] != "" {
		t.hasAttempt = true
		t.attempt, _ = strconv.ParseFloat(m[1], 64)
	}
	return t, true
}

func optEqual[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func canonicalOpt(p *string) *string {
	if p == nil {
		return nil
	}
	c := canonicalPlanPath(*p)
	return &c
}

// sameFinding is whether a legacy entry reads as the collected finding: same
// severity, file, line and message. The message may also match once the
// attempt's ADR renumber map is applied to the entry, because landing
// renumbers the records a finding cites after an early follow-up recorded
// it. Any other difference, a port or a year included, is a different
// finding (ADR 0101). The entry's file may also be the earlier collector's
// misreading of the finding's stored path (ADR 0108), but only when
// legacyPath allows it: callers consult that reading only when no finding
// matches the canonical path (ADR 0113).
func sameFinding(entry plan.LedgerEntry, finding CollectedFinding, collected RunFindings, legacyPath bool) bool {
	mapping := collected.Renumbered[finding.Task][finding.Attempt]
	legacyFile, hasLegacy := collected.LegacyFiles[finding.ID]
	sameMessage := entry.Message == finding.Message ||
		(len(mapping) > 0 && adr.ApplyAdrRenumbering(entry.Message, mapping) == finding.Message)
	sameFile := optEqual(canonicalOpt(entry.File), canonicalOpt(finding.File)) ||
		(legacyPath && hasLegacy && entry.File != nil && *entry.File == legacyFile)
	return entry.Severity == finding.Severity && sameFile && optEqual(entry.Line, finding.Line) && sameMessage
}

type positionKey struct{ task, position string }

type slotKey struct {
	task     string
	attempt  float64
	position string
}

// reconcileIds gives each collected finding the id the ledger already knows
// it by, or one that cannot collide with an entry from another attempt (ADR
// 0081).
//
// Unqualified ids name positions in the latest reviewed attempt, and the
// latest attempt moves while a run is unfinished. An entry records the
// attempt it came from, so a finding whose attempt and position are already
// in the ledger keeps that entry's id, and a finding whose unqualified id
// belongs to an entry from another attempt is qualified with its own
// attempt.
//
// An entry with no recorded attempt and no attempt segment predates that
// rule. Its attempt is the one collected attempt whose finding at its
// position it reads as. A finding whose id such an entry holds keeps the id
// only when the entry reads as that finding; otherwise it is qualified and
// added, so a mismatch keeps both and never drops the collected one (ADR
// 0091).
func reconcileIds(ledger plan.Ledger, collected RunFindings) []CollectedFinding {
	atSlot := map[positionKey][]CollectedFinding{}
	for _, f := range collected.Findings {
		t, ok := idTail(f.ID, f.RunID, f.Task)
		if !ok {
			continue
		}
		key := positionKey{f.Task, t.position}
		atSlot[key] = append(atSlot[key], f)
	}
	// The earlier collector's path reading identifies a legacy entry's
	// finding only when no finding at its position matches the canonical
	// path (ADR 0113).
	readsAs := func(entry plan.LedgerEntry, position string, f CollectedFinding) bool {
		if sameFinding(entry, f, collected, false) {
			return true
		}
		if !sameFinding(entry, f, collected, true) {
			return false
		}
		for _, g := range atSlot[positionKey{entry.Task, position}] {
			if sameFinding(entry, g, collected, false) {
				return false
			}
		}
		return true
	}
	legacyAttempt := func(entry plan.LedgerEntry, position string) (float64, bool) {
		var attempts []int
		for _, f := range atSlot[positionKey{entry.Task, position}] {
			if readsAs(entry, position, f) && !slices.Contains(attempts, f.Attempt) {
				attempts = append(attempts, f.Attempt)
			}
		}
		if len(attempts) == 1 {
			return float64(attempts[0]), true
		}
		return 0, false
	}
	attemptOf := func(entry plan.LedgerEntry) (float64, bool) {
		if entry.Attempt != nil {
			return float64(*entry.Attempt), true
		}
		t, ok := idTail(entry.ID, entry.RunID, entry.Task)
		if !ok {
			return 0, false
		}
		if t.hasAttempt {
			return t.attempt, true
		}
		if entry.RunID == collected.RunID {
			return legacyAttempt(entry, t.position)
		}
		return 0, false
	}
	byID := map[string]plan.LedgerEntry{}
	bySlot := map[slotKey]string{}
	for _, entry := range ledger.Findings {
		byID[entry.ID] = entry
		if entry.RunID != collected.RunID {
			continue
		}
		attempt, ok := attemptOf(entry)
		if !ok {
			continue
		}
		t, ok := idTail(entry.ID, entry.RunID, entry.Task)
		if !ok {
			continue
		}
		key := slotKey{entry.Task, attempt, t.position}
		if _, taken := bySlot[key]; !taken {
			bySlot[key] = entry.ID
		}
	}
	out := make([]CollectedFinding, len(collected.Findings))
	for i, f := range collected.Findings {
		out[i] = f
		t, ok := idTail(f.ID, f.RunID, f.Task)
		if !ok {
			continue
		}
		if known, ok := bySlot[slotKey{f.Task, float64(f.Attempt), t.position}]; ok {
			out[i].ID = known
			continue
		}
		owner, ok := byID[f.ID]
		if !ok || owner.RunID != collected.RunID {
			continue
		}
		// A legacy owner no single attempt claims is this finding only if it
		// matches it on the canonical path: the earlier collector's path
		// reading identifies an owner only when it selects a single attempt
		// (ADR 0116).
		var same bool
		if ownerAttempt, ok := attemptOf(owner); ok {
			same = ownerAttempt == float64(f.Attempt)
		} else {
			same = sameFinding(owner, f, collected, false)
		}
		if !same {
			out[i].ID = collected.RunID + ":" + f.Task + ":a" + strconv.Itoa(f.Attempt) + ":" + t.position
		}
	}
	return out
}

// RunFindingsMerge is what MergeRunFindings returns: the merged ledger, the
// entries it added, and by entry id the file the plan should use for an
// entry whose recorded path the earlier collector misread.
type RunFindingsMerge struct {
	Ledger    plan.Ledger
	Added     []plan.LedgerEntry
	PlanFiles map[string]string
}

// MergeRunFindings previews the ledger with the latest findings included,
// without writing it. An added entry that does not validate is an error, as
// MergeIntoLedger's is.
func MergeRunFindings(ledger plan.Ledger, collected RunFindings, round int) (RunFindingsMerge, error) {
	reconciled := reconcileIds(ledger, collected)
	// Tag a challenge only when the entry is first added (ADR 0008).
	incoming := make([]plan.LedgerEntry, len(reconciled))
	for i, f := range reconciled {
		attempt := f.Attempt
		entry := plan.LedgerEntry{
			ID:               f.ID,
			Round:            round,
			RunID:            f.RunID,
			Task:             f.Task,
			Attempt:          &attempt,
			Severity:         f.Severity,
			File:             f.File,
			Line:             f.Line,
			Message:          f.Message,
			Suggestion:       f.Suggestion,
			Status:           f.Status,
			LandedOverReview: f.LandedOverReview,
		}
		if earlier, ok := ReopenedEntry(ledger, entry); ok {
			id := earlier.ID
			entry.Reopens = &id
		}
		incoming[i] = entry
	}
	merged, err := MergeIntoLedger(ledger, incoming)
	if err != nil {
		return RunFindingsMerge{}, err
	}
	// An entry the earlier collector recorded with a misread path keeps it in
	// the append-only ledger; the plan uses the path the artifact names (ADR
	// 0108).
	existing := map[string]plan.LedgerEntry{}
	for _, entry := range ledger.Findings {
		existing[entry.ID] = entry
	}
	planFiles := map[string]string{}
	for i, f := range reconciled {
		legacy, hasLegacy := collected.LegacyFiles[collected.Findings[i].ID]
		entry, known := existing[f.ID]
		if hasLegacy && f.File != nil && known && entry.File != nil && *entry.File == legacy {
			planFiles[f.ID] = *f.File
		}
	}
	return RunFindingsMerge{Ledger: merged.Ledger, Added: merged.Added, PlanFiles: planFiles}, nil
}
