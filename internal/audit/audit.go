package audit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/followup"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// The names of the output files.
const (
	reportFile = "AUDIT.md"
	configFile = "kalfa.audit.yaml"
)

// Options are the options of Run.
type Options struct {
	// Cwd is a directory of the repository.
	Cwd string
	// Write also puts the outputs in the repository.
	Write bool
	// Setup runs the project's install commands first.
	Setup bool
	// Timeout is per check; 0 means DefaultTimeout.
	Timeout time.Duration
	// Flaky runs passing test commands a second time.
	Flaky bool
	// Now gives the audit its id.
	Now            time.Time
	CodexAvailable bool
	// Machine is the machine-wide slot pool (ADR 0331); nil takes no slot.
	Machine *process.MachineGateSlots
	// TotalMemoryBytes is the machine's RAM; 0 when unknown.
	TotalMemoryBytes uint64
	// Progress receives a line for a person at each step.
	Progress func(string)
}

// Result is what an audit found and where it is written (ADR 0359).
type Result struct {
	ID string `json:"id"`
	// Commit is the full sha of the audited commit.
	Commit  string        `json:"commit"`
	Project Project       `json:"project"`
	Setup   SetupResult   `json:"setup"`
	Checks  []CheckResult `json:"checks"`
	Skipped []Skipped     `json:"skipped"`
	// Findings has an entry for each broken check, also when the ledger
	// already has it.
	Findings []plan.LedgerEntry `json:"findings"`
	// NewFindings is how many of them the ledger did not have.
	NewFindings int `json:"newFindings"`
	// Dir is the audit's own directory, .kalfa/audit/<id>, as an absolute
	// path.
	Dir string `json:"dir"`
	// Written are the absolute paths of the output files: those in the
	// repository with Options.Write, otherwise those in Dir.
	Written []string `json:"written"`
	// Notes are things the user must be told.
	Notes []string `json:"notes"`
}

func (r *Result) note(format string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, args...))
}

// Error is an audit that could not run. A check that fails is not one.
type Error struct {
	Message string
}

func (e *Error) Error() string { return e.Message }

// Run audits the last commit of the repository opts.Cwd is in. The error is
// an *Error, or that of ctx when it was cancelled. After a cancellation
// nothing is written outside .kalfa. The Result holds what is known either way.
func Run(ctx context.Context, opts Options) (Result, error) {
	result := Result{
		Project: Project{
			Languages: []Language{}, Workspaces: []string{}, Install: []string{}, Has: (&tree{}).existing(),
		},
		Setup:    SetupResult{Commands: []string{}},
		Checks:   []CheckResult{},
		Skipped:  []Skipped{},
		Findings: []plan.LedgerEntry{},
		Written:  []string{},
		Notes:    []string{},
	}
	err := result.run(ctx, opts)
	if err != nil && (ctx.Err() == nil || !errors.Is(err, ctx.Err())) {
		var known *Error
		if !errors.As(err, &known) {
			err = &Error{Message: err.Error()}
		}
	}
	return result, err
}

func (r *Result) run(ctx context.Context, opts Options) error {
	if !git.IsRepo(opts.Cwd) {
		return &Error{"not a git repository — the audit checks out the last commit to run its checks"}
	}
	if !git.HasCommits(opts.Cwd) {
		return &Error{"this repository has no commits yet — make an initial commit first"}
	}
	root, err := git.TopLevel(opts.Cwd)
	if err != nil {
		return err
	}
	root = filepath.FromSlash(root)

	isolation, redactPatterns, err := r.settings(root)
	if err != nil {
		return err
	}
	// Read before anything runs, so that a malformed ledger does not waste a
	// long audit.
	ledger, err := plan.ReadLedger(root)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.createDir(root, opts.Now); err != nil {
		return err
	}
	changes, err := runner.UncommittedChanges(root)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		r.note("the audit measured the last commit: uncommitted changes in your checkout are not part of it")
	}

	if err := r.measure(ctx, root, isolation, redactPatterns, opts); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.write(root, ledger, isolation, opts)
}

// settings are the parts of the project's config the audit uses, or their
// defaults when there is no valid config.
func (r *Result) settings(root string) (config.Isolation, []string, error) {
	cfg, path, err := config.LoadConfig(root, "")
	if err == nil {
		return cfg.Isolation, cfg.Observability.RedactPatterns, nil
	}
	if present(path) {
		r.note("the existing config is not valid, so the audit used the default settings: %v", err)
	}
	isolation, issues := config.ParseIsolation(map[string]any{})
	if len(issues) > 0 {
		return config.Isolation{}, nil, fmt.Errorf("no default isolation: %v", issues)
	}
	return isolation, nil, nil
}

// createDir makes the audit's own directory. Its id is the time, so it
// refuses one that another audit has taken.
func (r *Result) createDir(root string, now time.Time) error {
	stateDir, err := state.EnsureStateDir(root, state.StateDir)
	if err != nil {
		return err
	}
	id := state.MakeRunId(now)
	dir := filepath.Join(stateDir, "audit", id)
	if err := os.MkdirAll(filepath.Dir(dir), 0o777); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o777); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &Error{"there already is an audit " + id + " — try again in a second"}
		}
		return err
	}
	r.ID, r.Dir = id, dir
	return nil
}

// measure runs the checks in a worktree of its own, which is gone when it
// returns.
func (r *Result) measure(ctx context.Context, root string, isolation config.Isolation, redactPatterns []string, opts Options) error {
	worktree, closeFn, err := OpenWorktree(root, isolation, r.ID)
	if err != nil {
		return err
	}
	defer func() {
		// The error names the path.
		if err := closeFn(); err != nil {
			r.note("%v", err)
		}
	}()

	if r.Commit, err = git.HeadSha(worktree); err != nil {
		return err
	}
	project, candidates, skipped, err := Discover(worktree)
	if err != nil {
		return err
	}
	r.Project = project
	r.Skipped = append(r.Skipped, skipped...)

	install := isolation.Setup
	if len(install) == 0 {
		install = project.Install
	}
	redactor := state.NewRedactor(redactPatterns, os.Environ())
	r.Checks, r.Setup, err = RunChecks(ctx, candidates, RunOptions{
		Dir:      worktree,
		LogDir:   filepath.Join(r.Dir, "logs"),
		Timeout:  opts.Timeout,
		Flaky:    opts.Flaky,
		Install:  install,
		Setup:    opts.Setup,
		Machine:  opts.Machine,
		Repo:     root,
		Redact:   func(text string) string { return redactor.Redact(text).Text },
		Progress: opts.Progress,
	})
	return err
}

// write renders the outputs and writes them. ledger is the one from before
// the checks.
func (r *Result) write(root string, ledger plan.Ledger, isolation config.Isolation, opts Options) error {
	// An entry added while the checks ran must not be lost.
	fresh, ledgerErr := plan.ReadLedger(root)
	if ledgerErr == nil {
		ledger = fresh
	}
	r.Findings = Findings(r.Checks, ledger)
	merged, err := followup.MergeIntoLedger(ledger, r.Findings)
	if err != nil {
		return err
	}
	r.NewFindings = len(merged.Added)

	ids := FindingIDs(r.Findings, r.Checks)
	configText := RenderConfig(ConfigInput{
		Project:          r.Project,
		Results:          r.Checks,
		CodexAvailable:   opts.CodexAvailable,
		Setup:            isolation.Setup,
		TotalMemoryBytes: opts.TotalMemoryBytes,
		FindingIDs:       ids,
	})
	report := RenderReport(ReportInput{
		Project:    r.Project,
		Results:    r.Checks,
		Skipped:    r.Skipped,
		Setup:      r.Setup,
		Commit:     r.Commit,
		FindingIDs: ids,
	})

	copies := []string{}
	for _, file := range []struct{ name, text string }{
		{reportFile, report},
		{configFile, configText},
		{plan.LedgerFile, plan.RenderLedger(merged.Ledger)},
	} {
		path := filepath.Join(r.Dir, file.name)
		if err := os.WriteFile(path, []byte(file.text), 0o666); err != nil {
			return err
		}
		copies = append(copies, path)
	}
	if !opts.Write {
		r.Written = copies
		return nil
	}

	// The ledger first: the least time between reading and writing it.
	switch {
	case ledgerErr != nil:
		r.note("%s changed while the checks ran and cannot be read, so the findings are only in %s: %v",
			plan.LedgerFile, filepath.Join(r.Dir, plan.LedgerFile), ledgerErr)
	case len(merged.Added) > 0:
		if err := plan.WriteLedger(root, merged.Ledger); err != nil {
			return err
		}
		r.Written = append(r.Written, plan.LedgerPath(root))
	}

	reportPath := filepath.Join(root, "docs", reportFile)
	if replaceable(reportPath) {
		if err := r.writeAtomic(root, reportPath, report); err != nil {
			return err
		}
	} else {
		r.note("%s was not written by the audit, so it is left alone. The report is in %s",
			reportPath, filepath.Join(r.Dir, reportFile))
	}
	if err := r.writeAtomic(root, filepath.Join(root, configFile), configText); err != nil {
		return err
	}
	return r.createConfig(root, configText)
}

func (r *Result) writeAtomic(root, path, text string) error {
	if err := state.WriteAtomic(root, path, text); err != nil {
		return err
	}
	r.Written = append(r.Written, path)
	return nil
}

// replaceable is whether path is free, or holds a report of an earlier
// audit. A file that cannot be read may be a person's.
func replaceable(path string) bool {
	if !present(path) {
		return true
	}
	text, err := os.ReadFile(path)
	return err == nil && strings.HasPrefix(string(text), ReportMarker)
}

// createConfig writes kalfa.yaml in a project that has no config.
func (r *Result) createConfig(root, text string) error {
	path := filepath.Join(root, "kalfa.yaml")
	if present(path) || present(filepath.Join(root, "kalfa.yml")) {
		return nil
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	if err = errors.Join(err, file.Close()); err != nil {
		// Half a config would be taken for the user's own.
		return errors.Join(err, os.Remove(path))
	}
	r.Written = append(r.Written, path)
	return nil
}
