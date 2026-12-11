package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// newQueueCmd is `kalfa queue` and its subcommands (queue.ts). queue itself
// has no action: bare, it prints its help to stderr and exits 1.
//
// The subcommands edit kalfa.queue.json in the current directory. None of
// them call an agent or run git, so they work in any directory, a git
// checkout or not. The three that edit the queue hold the queue lock from
// their read to their write, so concurrent edits serialize instead of
// overwriting each other.
//
// list is the exception while a queue is unfinished (ADR 0135's rule): it
// then shows that queue's saved goals from .kalfa/queue/, where `kalfa auto
// --queue` keeps their statuses, and does not read kalfa.queue.json
// (ADR 0304).
func newQueueCmd(env *Env) *command {
	queue := newCommand(env, "queue", "Manage kalfa.queue.json, the goals the autopilot works through")

	add := newCommand(env, "add", "Append a pending goal and print its id")
	add.argument("<goal>", "the sentence the planner gets")
	add.option("--spec <path>", "repository path to a document the planner must follow")
	add.setAction(guarded(env, func(inv *Invocation) error {
		cwd := env.Cwd
		goal := inv.Args[0]
		spec, hasSpec := inv.String("spec")
		if hasSpec {
			if problem := specProblem(cwd, spec); problem != "" {
				return errors.New(problem)
			}
		}
		var entry plan.Goal
		err := state.WithQueueLock(cwd, func() error {
			current, err := plan.ReadQueue(cwd)
			if err != nil {
				return err
			}
			entry = plan.Goal{ID: plan.NextGoalId(current), Goal: goal, Status: plan.GoalPending}
			if hasSpec {
				entry.Spec = &spec
			}
			goals := append(append([]plan.Goal{}, current.Goals...), entry)
			return plan.WriteQueue(cwd, plan.Queue{Version: current.Version, Goals: goals})
		})
		if err != nil {
			return err
		}
		writeString(env.Stdout, entry.ID+"\n")
		return nil
	}))
	queue.addCommand(add)

	list := newCommand(env, "list", "Show the queued goals and their status")
	list.option("--json", "print the queue file as JSON")
	list.setAction(guarded(env, func(inv *Invocation) error {
		running, err := newestUnfinishedQueue(env.Cwd)
		if err != nil {
			return err
		}
		var current plan.Queue
		if running != nil {
			current = plan.Queue{Version: 1, Goals: running.Goals}
		} else if current, err = plan.ReadQueue(env.Cwd); err != nil {
			return err
		}
		if inv.Bool("json") {
			text, err := stringifyIndent(current)
			if err != nil {
				return err
			}
			writeString(env.Stdout, text)
			return nil
		}
		if len(current.Goals) == 0 {
			writeString(env.Stdout, "the queue is empty\n")
			return nil
		}
		for _, goal := range current.Goals {
			writeString(env.Stdout, goalLine(goal)+"\n")
		}
		return nil
	}))
	queue.addCommand(list)

	remove := newCommand(env, "remove", "Remove a pending goal from the queue")
	remove.argument("<id>", "goal id, e.g. G1")
	remove.setAction(guarded(env, func(inv *Invocation) error {
		cwd, id := env.Cwd, inv.Args[0]
		err := state.WithQueueLock(cwd, func() error {
			current, err := plan.ReadQueue(cwd)
			if err != nil {
				return err
			}
			if err := pendingGoal(current, id); err != nil {
				return err
			}
			goals := []plan.Goal{}
			for _, g := range current.Goals {
				if g.ID != id {
					goals = append(goals, g)
				}
			}
			return plan.WriteQueue(cwd, plan.Queue{Version: current.Version, Goals: goals})
		})
		if err != nil {
			return err
		}
		writeString(env.Stdout, "removed "+id+"\n")
		return nil
	}))
	queue.addCommand(remove)

	skip := newCommand(env, "skip", "Mark a pending goal skipped")
	skip.argument("<id>", "goal id, e.g. G1")
	skip.setAction(guarded(env, func(inv *Invocation) error {
		cwd, id := env.Cwd, inv.Args[0]
		err := state.WithQueueLock(cwd, func() error {
			current, err := plan.ReadQueue(cwd)
			if err != nil {
				return err
			}
			if err := pendingGoal(current, id); err != nil {
				return err
			}
			goals := make([]plan.Goal, len(current.Goals))
			for i, g := range current.Goals {
				if g.ID == id {
					g.Status = plan.GoalSkipped
				}
				goals[i] = g
			}
			return plan.WriteQueue(cwd, plan.Queue{Version: current.Version, Goals: goals})
		})
		if err != nil {
			return err
		}
		writeString(env.Stdout, "skipped "+id+"\n")
		return nil
	}))
	queue.addCommand(skip)

	return queue
}

// guarded runs a subcommand body; any error becomes `kalfa: <message>` and
// exit code 1.
func guarded(env *Env, body func(inv *Invocation) error) Action {
	return func(_ context.Context, inv *Invocation) error {
		if err := body(inv); err != nil {
			return fail(env, err.Error())
		}
		return nil
	}
}

// pendingGoal refuses an id that is not in the queue or not pending (the
// same refusal for remove and skip).
func pendingGoal(q plan.Queue, id string) error {
	for _, g := range q.Goals {
		if g.ID == id {
			if g.Status != plan.GoalPending {
				return errors.New("goal " + id + " is " + string(g.Status) + "; only a pending goal can be removed")
			}
			return nil
		}
	}
	return errors.New("no goal " + id + " in the queue")
}

// specProblem is why `--spec <path>` is refused, or "" when it names a file
// in the checkout. A link inside the checkout that leads out of it is
// refused, by comparing real paths, as the queue's planner does (ADR 0127).
func specProblem(cwd, spec string) string {
	if spec == "" || !plan.IsRepoRelativePath(spec) {
		return "--spec " + spec + `: must be a repository-relative path, not absolute, without a drive letter and without ".."`
	}
	target := filepath.Join(cwd, spec)
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return "--spec " + spec + ": no such file in " + cwd
	}
	realCwd, err := runner.RealPath(cwd)
	if err != nil {
		return err.Error()
	}
	realTarget, err := runner.RealPath(target)
	if err != nil {
		return err.Error()
	}
	if !isInside(realCwd, realTarget) {
		return "--spec " + spec + ": leads outside the checkout " + cwd
	}
	return ""
}

// isInside is plan-goal.ts's lexical isInside, which queue.ts imports: true
// when path is root or lies beneath it, as path.relative decides it. A path
// on another volume is not inside (ADR 0249).
func isInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// goalLine is one goal on one line. Line breaks and other control
// characters in its text fields are written as escapes; --json keeps the
// original values.
func goalLine(g plan.Goal) string {
	parts := []string{g.ID, string(g.Status), oneLine(g.Goal)}
	if g.Spec != nil {
		parts = append(parts, "[spec: "+oneLine(*g.Spec)+"]")
	}
	if g.ChainID != nil {
		parts = append(parts, "chain "+oneLine(*g.ChainID))
	}
	if g.FinalBranch != nil {
		parts = append(parts, "branch "+oneLine(*g.FinalBranch))
	}
	if g.CostUSD != nil {
		parts = append(parts, "$"+jsstr.ToFixed(*g.CostUSD, 2))
	}
	return strings.Join(parts, "  ")
}

// oneLine is text with every control character (C0, DEL and C1) and
// Unicode line or paragraph separator escaped: \n, \r and \t by name, the
// rest as \uXXXX in lower-case hex.
func oneLine(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r <= 0x1f || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
