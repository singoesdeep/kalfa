package gc

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// CommandOptions are the flags of `kalfa gc` (GcCliOptions in
// src/cli/gc.ts). A nil pointer is a flag not given; Artifacts is false for
// `--no-artifacts`.
type CommandOptions struct {
	Keep, OlderThan *string
	Artifacts       *bool
	Yes, JSON       bool
}

// Seams are the test seams runGc passes through to planGc. The zero value
// means the real clock, state.IsProcessAlive and no protected run.
type Seams struct {
	Now             time.Time
	IsAlive         func(int) bool
	ProtectedRunIDs []string
}

// RunCommand is runGc: the body of `kalfa gc`, with its output sink and test
// seams passed in. It lists what it would remove, or with Yes removes it.
// The CLI wrapper adds the `kalfa: ` prefix to a returned error and sets the
// exit code (ADR 0229).
func RunCommand(cwd string, opts CommandOptions, write func(string), seams Seams) error {
	// Without a kalfa.yaml the default worktree root applies; a kalfa.yaml
	// that does not load fails the command (it may move the root).
	isolation := config.Isolation{}
	if _, err := os.Stat(config.FindConfigPath(cwd, "")); err == nil {
		cfg, _, err := config.LoadConfig(cwd, "")
		if err != nil {
			return err
		}
		isolation = cfg.Isolation
	}
	// isolation.gc supplies the defaults; a flag given on the command line wins.
	defaults := Defaults(isolation.GC)
	keep := 3
	if opts.Keep != nil {
		n, err := parseCount("--keep", *opts.Keep)
		if err != nil {
			return err
		}
		keep = n
	} else if defaults.Keep != nil {
		keep = *defaults.Keep
	}
	olderThanDays := defaults.OlderThanDays
	if opts.OlderThan != nil {
		n, err := parseDays(*opts.OlderThan)
		if err != nil {
			return err
		}
		olderThanDays = &n
	}
	artifacts := defaults.Artifacts
	if opts.Artifacts != nil {
		artifacts = *opts.Artifacts
	}
	var protected map[string]bool
	if seams.ProtectedRunIDs != nil {
		protected = map[string]bool{}
		for _, id := range seams.ProtectedRunIDs {
			protected[id] = true
		}
	}
	plan, err := PlanGc(cwd, isolation, Options{
		Keep:            &keep,
		OlderThanDays:   olderThanDays,
		Artifacts:       artifacts,
		Now:             seams.Now,
		IsAlive:         seams.IsAlive,
		ProtectedRunIDs: protected,
	})
	if err != nil {
		return err
	}

	if !opts.Yes {
		if opts.JSON {
			text, err := stringify(plan)
			if err != nil {
				return err
			}
			write(text)
			return nil
		}
		write(describePlan(plan))
		write("nothing deleted; pass --yes to remove\n")
		return nil
	}

	results := ApplyGc(plan)
	if opts.JSON {
		text, err := stringify(results)
		if err != nil {
			return err
		}
		write(text)
		return nil
	}
	if len(results) == 0 {
		write("nothing to remove\n")
	}
	for _, r := range results {
		owner := r.RunID
		if owner == "" {
			owner = "queue " + r.QueueID
		}
		write(owner + "  " + string(r.Kind) + "  " + r.Path + "  " + r.Result + "\n")
	}
	return nil
}

// stringify is `${JSON.stringify(v, null, 2)}\n`.
func stringify(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	text, err := jsstr.StringifyIndent(raw, "  ")
	if err != nil {
		return "", err
	}
	return text + "\n", nil
}

func describePlan(plan GcPlan) string {
	if len(plan.Candidates) == 0 {
		return "no finished run to collect\n"
	}
	lines := []string{}
	var total int64
	for _, c := range plan.Candidates {
		var frees int64
		for _, p := range c.Paths {
			if p.Skip == "" {
				frees += p.Bytes
			}
		}
		total += frees
		owner := "queue " + c.QueueID + " planning worktrees"
		if c.RunID != "" {
			owner = "run " + c.RunID
		}
		lines = append(lines, owner+" (finished "+c.FinishedAt+"): would free "+FormatBytes(frees))
		if len(c.Paths) == 0 {
			lines = append(lines, "  nothing left on disk")
		}
		for _, p := range c.Paths {
			size := FormatBytes(p.Bytes)
			if p.Skip != "" {
				size = "skipped: " + p.Skip
			}
			lines = append(lines, "  "+string(p.Kind)+"  "+p.Path+"  "+size)
		}
	}
	lines = append(lines, "in all: would free "+FormatBytes(total))
	return strings.Join(lines, "\n") + "\n"
}

// wholeNumber is /^\d+$/; JavaScript's \d is ASCII only.
var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

func parseCount(flag, value string) (int, error) {
	if !wholeNumber.MatchString(value) {
		return 0, errors.New(flag + " " + value + ": must be a whole number, 0 or more")
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		// All digits, too large for an int: Number() gives a huge count,
		// which keeps every run, as this does.
		// TODO(port): ADR 0229 — the kept reason names math.MaxInt, not
		// JavaScript's Number(value).
		return math.MaxInt, nil
	}
	return n, nil
}

func parseDays(value string) (float64, error) {
	n := jsstr.Number(value)
	if jsstr.Trim(value) == "" || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0, errors.New("--older-than " + value + ": must be a number of days, 0 or more")
	}
	return n, nil
}
