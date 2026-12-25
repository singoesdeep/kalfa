package state

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// An autopilot chain's state, .kalfa/auto/<chainId>.json, ported from
// src/auto/state.ts. The TypeScript writes JSON.stringify(chain) of the
// objects src/auto/index.ts builds, so the structs below declare their fields
// in that runtime insertion order, not in the interface's order (ADR 0201).
// Keys a file has that the structs do not know are kept in Extra and written
// after the known keys, as the run record types do (ADR 0188).

// EndReason is why an autopilot chain ended or stopped.
type EndReason string

const (
	EndInterrupted         EndReason = "interrupted"
	EndProviderUnavailable EndReason = "provider_unavailable"
	EndRunStopped          EndReason = "run_stopped"
	EndConverged           EndReason = "converged"
	EndMaxRounds           EndReason = "max_rounds"
	EndStalled             EndReason = "stalled"
	EndCost                EndReason = "cost"
	EndFollowupFailed      EndReason = "followup_failed"
)

// RoundStatus is an AutoRound's status: pending, running, finished,
// interrupted or stopped.
type RoundStatus string

// ChainPhase is a chain's phase: run, followup or ended.
type ChainPhase string

// RoundBlocked is a task a round left blocked, and where its work is parked.
type RoundBlocked struct {
	TaskID string  `json:"taskId"`
	Reason *string `json:"reason,omitempty"`
	Parked *string `json:"parked,omitempty"`
}

// RoundProtected is a task whose protected paths a round recorded.
type RoundProtected struct {
	TaskID string   `json:"taskId"`
	Paths  []string `json:"paths"`
}

// SeverityCounts is Record<Severity, number>, in severityCounts' key order.
type SeverityCounts struct {
	Blocker int `json:"blocker"`
	Major   int `json:"major"`
	Minor   int `json:"minor"`
}

// AutoRound is one round of a chain: one run and its follow-up. Fields are in
// the order nextRound builds the object, then the keys added later.
type AutoRound struct {
	RunID       string  `json:"runId"`
	Branch      string  `json:"branch"`
	StartPoint  string  `json:"startPoint"`
	Worktree    string  `json:"worktree"`
	ParentRunID *string `json:"parentRunId,omitempty"`
	// "pending", "running", "finished", "interrupted" or "stopped".
	Status  RoundStatus    `json:"status"`
	CostUsd float64        `json:"costUsd"`
	Done    int            `json:"done"`
	Blocked []RoundBlocked `json:"blocked"`
	// The tasks the round's run left skipped behind a blocked one. Absent in
	// chains saved before it was recorded, and omitted when empty.
	Skipped []string `json:"skipped,omitempty"`
	// The blocked or skipped tasks a replan took out of the run's plan: their
	// replacements carry the work, so they are not unfinished. Omitted when
	// empty.
	Replaced  []string         `json:"replaced,omitempty"`
	Protected []RoundProtected `json:"protected"`
	// The done tasks that were reviewed against criteria and by no test.
	// Omitted when empty.
	Reviewed        []RoundReviewed `json:"reviewed,omitempty"`
	Raised          int             `json:"raised"`
	Fixed           int             `json:"fixed"`
	Rejected        int             `json:"rejected"`
	Open            SeverityCounts  `json:"open"`
	OpenAtThreshold int             `json:"openAtThreshold"`
	OpenIDs         []string        `json:"openIds"`
	FollowupBase    *string         `json:"followupBase,omitempty"`
	FollowupCommit  *string         `json:"followupCommit,omitempty"`
	// Extra holds the keys read from disk that AutoRound does not know.
	Extra Extra `json:"-"`
}

// Unfinished is the ids of the tasks round index of a chain left blocked
// or skipped and a follow-up retries, blocked first, in recorded order. A
// follow-up round's own findings tasks (F<index>.<n>) are left out: their
// findings stay open in the ledger and the next follow-up plans them again
// (ADR 0322). Tasks a replan retired (Replaced) are left out too.
func (r AutoRound) Unfinished(index int) []string {
	prefix := "F" + strconv.Itoa(index) + "."
	ids := []string{}
	add := func(id string) {
		if slices.Contains(r.Replaced, id) {
			return
		}
		if index > 0 && strings.HasPrefix(id, prefix) {
			if _, err := strconv.Atoi(id[len(prefix):]); err == nil {
				return
			}
		}
		ids = append(ids, id)
	}
	for _, b := range r.Blocked {
		add(b.TaskID)
	}
	for _, id := range r.Skipped {
		add(id)
	}
	return ids
}

// LastRoundUnfinished is Unfinished of the chain's last round that ran: the
// work its final branch is still missing. A pending round (planned, never
// run) is passed over.
func (c ChainState) LastRoundUnfinished() []string {
	for i := len(c.Runs) - 1; i >= 0; i-- {
		if c.Runs[i].Status == "pending" {
			continue
		}
		return c.Runs[i].Unfinished(i)
	}
	return []string{}
}

// ChainState is a whole autopilot chain. Fields are in the order the chain
// literal in src/auto/index.ts builds them (baseCommit before baseBranch),
// then lastStop and endReason, which are added later.
type ChainState struct {
	ChainID            string           `json:"chainId"`
	StartedAt          string           `json:"startedAt"`
	Settings           config.Autopilot `json:"settings"`
	MaxFindingsPerTask int              `json:"maxFindingsPerTask"`
	BranchTemplate     string           `json:"branchTemplate"`
	BaseCommit         string           `json:"baseCommit"`
	BaseBranch         *string          `json:"baseBranch,omitempty"`
	PlanPath           string           `json:"planPath"`
	// Round zero's plan as loaded when the chain started. A resume runs this
	// snapshot, not whatever PlanPath holds by then. nil in chains saved
	// before it was recorded.
	Plan     *plan.Plan         `json:"plan,omitempty"`
	Runs     []AutoRound        `json:"runs"`
	Residual []plan.LedgerEntry `json:"residual"`
	// "run", "followup" or "ended".
	Phase ChainPhase `json:"phase"`
	// "interrupted" or "provider_unavailable": a resumable stop.
	LastStop *string `json:"lastStop,omitempty"`
	// Never EndInterrupted, and never EndProviderUnavailable in chains this
	// version saves (ADR 0316).
	EndReason *EndReason `json:"endReason,omitempty"`
	// Extra holds the keys read from disk that ChainState does not know.
	Extra Extra `json:"-"`
}

var (
	roundKeys = []string{
		"runId", "branch", "startPoint", "worktree", "parentRunId", "status", "costUsd", "done",
		"blocked", "skipped", "replaced", "protected", "reviewed", "raised", "fixed", "rejected", "open", "openAtThreshold", "openIds",
		"followupBase", "followupCommit",
	}
	chainKeys = []string{
		"chainId", "startedAt", "settings", "maxFindingsPerTask", "branchTemplate", "baseCommit",
		"baseBranch", "planPath", "plan", "runs", "residual", "phase", "lastStop", "endReason",
	}
)

// MarshalJSON writes the round's known keys in field order, then Extra's.
// nil slices are written as [], as the TypeScript never holds undefined there.
func (r AutoRound) MarshalJSON() ([]byte, error) {
	type plain AutoRound
	if r.Blocked == nil {
		r.Blocked = []RoundBlocked{}
	}
	protected := make([]RoundProtected, len(r.Protected))
	for i, p := range r.Protected {
		if p.Paths == nil {
			p.Paths = []string{}
		}
		protected[i] = p
	}
	r.Protected = protected
	if r.OpenIDs == nil {
		r.OpenIDs = []string{}
	}
	return marshalObject(plain(r), roundKeys, r.Extra)
}

// UnmarshalJSON reads the known keys and keeps the others in Extra.
func (r *AutoRound) UnmarshalJSON(data []byte) error {
	type plain AutoRound
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	extra, err := unknownKeys(data, roundKeys)
	if err != nil {
		return err
	}
	*r = AutoRound(out)
	r.Extra = extra
	return nil
}

// MarshalJSON writes the chain's known keys in field order, then Extra's.
// nil Runs and Residual are written as [].
func (c ChainState) MarshalJSON() ([]byte, error) {
	type plain ChainState
	if c.Runs == nil {
		c.Runs = []AutoRound{}
	}
	if c.Residual == nil {
		c.Residual = []plan.LedgerEntry{}
	}
	return marshalObject(plain(c), chainKeys, c.Extra)
}

// UnmarshalJSON reads the known keys and keeps the others in Extra.
func (c *ChainState) UnmarshalJSON(data []byte) error {
	type plain ChainState
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	extra, err := unknownKeys(data, chainKeys)
	if err != nil {
		return err
	}
	*c = ChainState(out)
	c.Extra = extra
	return nil
}

// unknownKeys collects the keys of the JSON object data that are not in
// known, in document order, with their JSON text. A repeated key keeps its
// first position and its last value, as JSON.parse does.
func unknownKeys(data []byte, known []string) (Extra, error) {
	var extra Extra
	fields, err := objectFields(data)
	if err != nil {
		return extra, err
	}
	for _, f := range fields {
		if !contains(known, f.key) {
			extra.setRaw(f.key, append(json.RawMessage(nil), f.val...))
		}
	}
	return extra, nil
}

// AutoDir is where chain states live: <cwd>/.kalfa/auto.
func AutoDir(cwd string) string {
	return filepath.Join(cwd, StateDir, "auto")
}

// WriteAtomic writes content to path through a temp file and a rename. path
// is resolved against the process's working directory and must stay inside
// cwd's tree (git.CheckedTreePath) before any directory is made. The temp
// file, `<path>.<random>.tmp`, is created exclusively and always removed.
func WriteAtomic(cwd, path, content string) (err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	path, err = git.CheckedTreePath(cwd, abs, "file")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	suffix, err := randomUUID()
	if err != nil {
		return err
	}
	tmp := path + "." + suffix + ".tmp"
	defer func() {
		// rmSync(tmp, { force: true }): a missing file is not an error.
		if rmErr := os.Remove(tmp); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) && err == nil {
			err = rmErr
		}
	}()
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(content)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return os.Rename(tmp, path)
}

// randomUUID is crypto.randomUUID(): a random version 4 UUID.
func randomUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// stringifyIndent2 is JSON.stringify(v, null, 2) plus a newline.
func stringifyIndent2(v any) (string, error) {
	raw, err := encodeJSON(v)
	if err != nil {
		return "", err
	}
	text, err := jsstr.StringifyIndent(raw, "  ")
	if err != nil {
		return "", err
	}
	return text + "\n", nil
}

// SaveChain writes the chain as two-space JSON and a newline to
// .kalfa/auto/<chainId>.json under cwd.
func SaveChain(cwd string, chain ChainState) error {
	text, err := stringifyIndent2(chain)
	if err != nil {
		return err
	}
	return WriteAtomic(cwd, filepath.Join(AutoDir(cwd), chain.ChainID+".json"), text)
}

var autoRunIDPattern = regexp.MustCompile(`^\d{8}-\d{6}$`)
var autoRunFilePattern = regexp.MustCompile(`^\d{8}-\d{6}\.json$`)

// IsAutoRunId reports whether id is a run id as MakeRunId writes it: eight
// digits, a dash and six digits.
func IsAutoRunId(id string) bool {
	return autoRunIDPattern.MatchString(id)
}

// ReadChainFile reads the chain state at path, which must be the chain id's:
// its chainId and its first round's runId are id, it has a string startedAt,
// and every round's runId is a run id. Anything else, including a value the
// structs cannot hold, is `invalid autopilot chain state at <path>`. A file
// that is not JSON returns the decoder's error.
func ReadChainFile(path, id string) (ChainState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ChainState{}, err
	}
	return ParseChainFile(data, path, id)
}

// ParseChainFile is ReadChainFile on the bytes already read from path: the
// same checks and the same errors, for a caller that also needs the bytes.
func ParseChainFile(data []byte, path, id string) (ChainState, error) {
	var probe json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return ChainState{}, err
	}
	invalid := errors.New("invalid autopilot chain state at " + path)
	doc, err := jsstr.Parse(data)
	if err != nil || !validChain(doc, id) {
		return ChainState{}, invalid
	}
	var chain ChainState
	if err := json.Unmarshal(bytes.TrimSpace(data), &chain); err != nil {
		return ChainState{}, invalid
	}
	return chain, nil
}

// validChain is readChainFile's check on the parsed document.
func validChain(doc any, id string) bool {
	chain, ok := doc.(*jsstr.Object)
	if !ok {
		return false
	}
	if v, _ := chain.Get("chainId"); v != any(id) {
		return false
	}
	if v, _ := chain.Get("startedAt"); !isString(v) {
		return false
	}
	runsValue, _ := chain.Get("runs")
	runs, ok := runsValue.([]any)
	if !ok || len(runs) == 0 {
		return false
	}
	for i, run := range runs {
		obj, ok := run.(*jsstr.Object)
		if !ok {
			return false
		}
		v, _ := obj.Get("runId")
		runID, ok := v.(string)
		if !ok || !IsAutoRunId(runID) || (i == 0 && runID != id) {
			return false
		}
	}
	return true
}

func isString(v any) bool {
	_, ok := v.(string)
	return ok
}

// NewestChainFirst orders chains newest first: by startedAt, then chainId,
// both descending. It returns a negative number when a sorts before b.
//
// The TypeScript compares with localeCompare. Byte comparison gives the same
// order here: startedAt is toISOString's fixed-width yyyy-mm-ddThh:mm:ss.sssZ
// and chainId is IsAutoRunId's eight digits, a dash and six digits, so two
// values of the same shape first differ at a digit, and ICU collation orders
// the digits 0-9 as their bytes do.
func NewestChainFirst(a, b ChainState) int {
	if c := strings.Compare(b.StartedAt, a.StartedAt); c != 0 {
		return c
	}
	return strings.Compare(b.ChainID, a.ChainID)
}

// ReadChains reads every chain state under <cwd>/<stateDir>/auto (".kalfa"
// when stateDir is empty), newest first. A missing directory has none; only
// files named <run id>.json are read, and any of them that is invalid fails
// the whole read.
func ReadChains(cwd, stateDir string) ([]ChainState, error) {
	if stateDir == "" {
		stateDir = StateDir
	}
	dir := filepath.Join(cwd, stateDir, "auto")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []ChainState{}, nil
		}
		return nil, err
	}
	chains := []ChainState{}
	for _, entry := range entries {
		name := entry.Name()
		if !autoRunFilePattern.MatchString(name) {
			continue
		}
		chain, err := ReadChainFile(filepath.Join(dir, name), strings.TrimSuffix(name, ".json"))
		if err != nil {
			return nil, err
		}
		chains = append(chains, chain)
	}
	sort.SliceStable(chains, func(i, j int) bool { return NewestChainFirst(chains[i], chains[j]) < 0 })
	return chains, nil
}
