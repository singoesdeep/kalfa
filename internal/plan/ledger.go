package plan

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The committed findings ledger, kalfa.findings.json at the repo root, ported
// from the schema and file half of src/followup/ledger.ts. The follow-up logic
// that merges into it (mergeIntoLedger, roundFor, reopenedEntry) belongs to
// internal/followup (G4), which imports these types from here (ADR 0198).
//
// Committed rather than kept under .kalfa/ so that every worktree a follow-up
// run creates sees it, and so that a builder handling a finding records the
// outcome in the same commit as the fix. Builders edit the file by hand, so
// both the ledger and its entries are passthrough: keys this schema does not
// know survive a rewrite (ADR 0199).

// LedgerFile is the ledger's file name at the repository root.
const LedgerFile = "kalfa.findings.json"

// FindingStatus is a ledger entry's status.
type FindingStatus string

// The three finding statuses.
const (
	FindingOpen     FindingStatus = "open"
	FindingFixed    FindingStatus = "fixed"
	FindingRejected FindingStatus = "rejected"
)

var findingStatuses = []string{"open", "fixed", "rejected"}
var severities = []string{"blocker", "major", "minor"}

// LedgerEntry is one finding. Its fields are in LedgerEntrySchema's
// declaration order, which is the order RenderLedger writes them in. Optional
// scalars are nil (or false, for LandedOverReview) when absent.
type LedgerEntry struct {
	// Stable id, `<runId>:<task>:<n>`.
	ID      string
	Round   int
	RunID   string
	Task    string
	Attempt *int
	// "blocker", "major" or "minor".
	Severity   string
	File       *string
	Line       *int
	Message    string
	Suggestion *string
	Status     FindingStatus
	// The finding blocked an attempt of a task that landed over review. The
	// schema only admits the literal true, so false means absent.
	LandedOverReview bool
	// For fixed: the regression test.
	Test *string
	// For rejected: the ADR number.
	Adr *string
	// The id of the rejected entry this finding challenges.
	Reopens *string
	// Extra holds the keys the schema does not know, in the document's
	// order, with values in jsstr.Parse's form (convert Go values with
	// jsstr.FromGo). nil when there are none.
	Extra *jsstr.Object
}

// Ledger is the whole findings file.
type Ledger struct {
	Version  int
	Findings []LedgerEntry
	// Extra holds the root keys the schema does not know; see
	// LedgerEntry.Extra.
	Extra *jsstr.Object
}

var ledgerKeys = []string{"version", "findings"}
var ledgerEntryKeys = []string{
	"id", "round", "runId", "task", "attempt", "severity", "file", "line", "message",
	"suggestion", "status", "landedOverReview", "test", "adr", "reopens",
}

// LedgerError is a ledger that cannot be read or does not validate.
type LedgerError struct {
	Message string
	Path    string
}

func (e *LedgerError) Error() string { return e.Message }

// LedgerPath is the ledger's path under cwd.
func LedgerPath(cwd string) string {
	return filepath.Join(cwd, LedgerFile)
}

// ReadLedger reads the ledger, or returns an empty one ({1, []}) when there
// is none yet. A malformed ledger is a *LedgerError.
func ReadLedger(cwd string) (Ledger, error) {
	path := LedgerPath(cwd)
	// existsSync: any failure to stat is "no ledger".
	if _, err := os.Stat(path); err != nil {
		return Ledger{Version: 1, Findings: []LedgerEntry{}}, nil
	}
	text, err := os.ReadFile(path)
	if err == nil {
		err = jsonSyntaxError(text)
	}
	if err != nil {
		// The text after the prefix is Go's, not JSON.parse's; it is exempt
		// from byte parity for the reasons ADR 0158 gives for the config
		// loader's parser messages.
		return Ledger{}, &LedgerError{Message: LedgerFile + " is not valid JSON: " + err.Error(), Path: path}
	}
	ordered, err := jsstr.Parse(text)
	if err != nil {
		return Ledger{}, &LedgerError{Message: LedgerFile + " is not valid JSON: " + err.Error(), Path: path}
	}
	ledger, issues := parseLedger(ordered)
	if len(issues) > 0 {
		return Ledger{}, &LedgerError{
			Message: LedgerFile + " is not a valid findings ledger:\n" + validation.FormatIssueLines(issues),
			Path:    path,
		}
	}
	return ledger, nil
}

// RenderLedger is JSON.stringify(ledger, null, 2) plus a newline: the known
// keys in schema order, then each object's Extra keys in their order (with
// integer-like keys first overall, as JavaScript orders them).
func RenderLedger(ledger Ledger) string {
	root := jsstr.NewObject()
	root.Set("version", ledger.Version)
	findings := make([]any, 0, len(ledger.Findings))
	for _, entry := range ledger.Findings {
		findings = append(findings, entry.object())
	}
	root.Set("findings", findings)
	setExtra(root, ledger.Extra)
	text, err := jsstr.StringifyIndent(json.RawMessage(jsstr.Encode(root)), "  ")
	if err != nil {
		// Encode always writes valid JSON.
		panic("plan: RenderLedger: " + err.Error())
	}
	return text + "\n"
}

// WriteLedger writes RenderLedger(ledger) to the ledger file.
func WriteLedger(cwd string, ledger Ledger) error {
	return os.WriteFile(LedgerPath(cwd), []byte(RenderLedger(ledger)), 0o644)
}

func (e LedgerEntry) object() *jsstr.Object {
	o := jsstr.NewObject()
	o.Set("id", e.ID)
	o.Set("round", e.Round)
	o.Set("runId", e.RunID)
	o.Set("task", e.Task)
	if e.Attempt != nil {
		o.Set("attempt", *e.Attempt)
	}
	o.Set("severity", e.Severity)
	setOptString(o, "file", e.File)
	if e.Line != nil {
		o.Set("line", *e.Line)
	}
	o.Set("message", e.Message)
	setOptString(o, "suggestion", e.Suggestion)
	o.Set("status", string(e.Status))
	if e.LandedOverReview {
		o.Set("landedOverReview", true)
	}
	setOptString(o, "test", e.Test)
	setOptString(o, "adr", e.Adr)
	setOptString(o, "reopens", e.Reopens)
	setExtra(o, e.Extra)
	return o
}

func setOptString(o *jsstr.Object, key string, v *string) {
	if v != nil {
		o.Set(key, *v)
	}
}

// setExtra appends extra's keys to o. A key o already has (one Go code put
// in Extra by mistake) keeps the typed value, as Set would overwrite it.
func setExtra(o *jsstr.Object, extra *jsstr.Object) {
	if extra == nil {
		return
	}
	for _, k := range extra.Keys() {
		if _, known := o.Get(k); known {
			continue
		}
		v, _ := extra.Get(k)
		o.Set(k, v)
	}
}

// extraOf collects the keys of the ordered object v that are not in known,
// in v's order. __proto__ is dropped, as zod's passthrough drops it.
func extraOf(v any, known []string) *jsstr.Object {
	obj, ok := v.(*jsstr.Object)
	if !ok {
		return nil
	}
	var out *jsstr.Object
	for _, k := range obj.Keys() {
		if k == "__proto__" || slices.Contains(known, k) {
			continue
		}
		if out == nil {
			out = jsstr.NewObject()
		}
		val, _ := obj.Get(k)
		out.Set(k, val)
	}
	return out
}

// parseLedger validates a value in jsstr.Parse's form as LedgerSchema does.
// Validation runs over the plain view of the value, so messages name types
// as zod does; the ordered value supplies the passed-through keys.
func parseLedger(ordered any) (Ledger, []validation.Issue) {
	p := &parser{}
	raw := plainValue(ordered)
	var path []string
	obj, ok := validation.AsObject(raw)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(raw)))
		return Ledger{}, p.issues
	}
	var ledger Ledger
	if n, ok := numberOf(obj["version"]); ok && n == 1 {
		ledger.Version = 1
	} else {
		p.add(validation.InvalidLiteral([]string{"version"}, 1))
	}

	ledger.Findings = []LedgerEntry{}
	if findings, present := obj["findings"]; present {
		findingsPath := []string{"findings"}
		if arr, ok := findings.([]any); !ok {
			p.add(validation.InvalidType(findingsPath, "array", validation.Kind(findings)))
		} else {
			var orderedArr []any
			if root, ok := ordered.(*jsstr.Object); ok {
				v, _ := root.Get("findings")
				orderedArr, _ = v.([]any)
			}
			for i, el := range arr {
				var orderedEl any
				if i < len(orderedArr) {
					orderedEl = orderedArr[i]
				}
				entry := p.ledgerEntry(el, orderedEl, validation.Join(findingsPath, validation.Index(i)))
				ledger.Findings = append(ledger.Findings, entry)
			}
		}
	}
	ledger.Extra = extraOf(ordered, ledgerKeys)
	if len(p.issues) > 0 {
		return Ledger{}, p.issues
	}
	return ledger, nil
}

func (p *parser) ledgerEntry(v, ordered any, path []string) LedgerEntry {
	obj, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return LedgerEntry{}
	}
	var e LedgerEntry
	field := func(key string) (any, bool, []string) {
		val, present := obj[key]
		return val, present, validation.Join(path, key)
	}
	str := func(key string, minLen int) string {
		val, present, at := field(key)
		s, _ := p.str(val, present, at, minLen)
		return s
	}
	integer := func(key string, minimum *float64) int {
		val, present, at := field(key)
		n, _ := p.integer(val, present, at, minimum)
		return n
	}
	optInteger := func(key string, minimum *float64) *int {
		val, present, at := field(key)
		if !present {
			return nil
		}
		n, _ := p.integer(val, true, at, minimum)
		return &n
	}
	optStr := func(key string) *string {
		val, present, at := field(key)
		s, _ := p.optString(val, present, at)
		return s
	}
	one := 1.0

	e.ID = str("id", 1)
	e.Round = integer("round", &one)
	e.RunID = str("runId", 1)
	e.Task = str("task", 1)
	e.Attempt = optInteger("attempt", &one)
	severity, present, at := field("severity")
	e.Severity, _ = p.enum(severity, present, at, severities)
	e.File = optStr("file")
	e.Line = optInteger("line", nil)
	e.Message = str("message", 0)
	e.Suggestion = optStr("suggestion")
	status, present, at := field("status")
	s, _ := p.enum(status, present, at, findingStatuses)
	e.Status = FindingStatus(s)
	if landed, present, at := field("landedOverReview"); present {
		if b, ok := landed.(bool); ok && b {
			e.LandedOverReview = true
		} else {
			p.add(validation.InvalidLiteral(at, true))
		}
	}
	e.Test = optStr("test")
	e.Adr = optStr("adr")
	e.Reopens = optStr("reopens")
	e.Extra = extraOf(ordered, ledgerEntryKeys)
	return e
}

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// integer parses z.number().int(), with an optional .min(minimum). An
// integer beyond ±Number.MAX_SAFE_INTEGER, which zod accepts but a Go int
// cannot always hold exactly, is reported with zod's .safe() message (ADR
// 0199).
func (p *parser) integer(v any, present bool, path []string, minimum *float64) (int, validation.Status) {
	if !present {
		p.add(validation.Required(path))
		return 0, validation.Aborted
	}
	f, ok := numberOf(v)
	if !ok {
		p.add(validation.InvalidType(path, "number", validation.Kind(v)))
		return 0, validation.Aborted
	}
	status := validation.Valid
	isInt := !math.IsInf(f, 0) && f == math.Trunc(f)
	if !isInt {
		p.add(validation.NotInteger(path))
		status = validation.Dirty
	}
	if minimum != nil && f < *minimum {
		p.add(validation.NumberTooSmall(path, *minimum, true))
		status = validation.Dirty
	}
	if isInt && f > maxSafeInteger {
		p.add(validation.NumberTooBig(path, maxSafeInteger, true))
		return 0, validation.Dirty
	}
	if isInt && f < -maxSafeInteger {
		p.add(validation.NumberTooSmall(path, -maxSafeInteger, true))
		return 0, validation.Dirty
	}
	if !isInt {
		return 0, status
	}
	return int(f), status
}

// optString parses z.string().optional(): nil when absent.
func (p *parser) optString(v any, present bool, path []string) (*string, validation.Status) {
	if !present {
		return nil, validation.Valid
	}
	s, st := p.str(v, true, path, 0)
	if st == validation.Aborted {
		return nil, st
	}
	return &s, st
}

// enum parses a required z.enum(options).
func (p *parser) enum(v any, present bool, path []string, options []string) (string, validation.Status) {
	if !present {
		p.add(validation.Required(path))
		return "", validation.Aborted
	}
	if s, ok := v.(string); ok && slices.Contains(options, s) {
		return s, validation.Valid
	}
	p.add(validation.InvalidEnum(path, options, v))
	return "", validation.Aborted
}

// MarshalJSON writes the entry as RenderLedger writes it inside the ledger:
// the schema's keys in declaration order, then Extra's, as JSON.stringify
// writes a parsed entry. Other packages that hold entries (internal/state's
// chain residual) serialise them through it.
func (e LedgerEntry) MarshalJSON() ([]byte, error) {
	return []byte(jsstr.Encode(e.object())), nil
}

// UnmarshalJSON reads one entry as LedgerEntrySchema parses it, keeping the
// keys it does not know in Extra. An entry that does not validate is an error
// listing every issue.
func (e *LedgerEntry) UnmarshalJSON(data []byte) error {
	ordered, err := jsstr.Parse(data)
	if err != nil {
		return err
	}
	p := &parser{}
	entry := p.ledgerEntry(plainValue(ordered), ordered, nil)
	if len(p.issues) > 0 {
		return errors.New("invalid ledger entry:\n" + validation.FormatValidationErrors(p.issues))
	}
	*e = entry
	return nil
}
