package plan

import (
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// What a plan's dependency graph costs if it is wrong.
//
// PlanSchema already checks that a graph is *coherent*: ids resolve, nothing
// depends on itself, there are no cycles. None of that says the edges are
// real, and an invented edge is not free. Nothing here can tell a real edge
// from an invented one; it puts the two mechanical facts in front of the
// reader before the run: the shape of the graph, and what each task's
// failure would take down with it.
//
// Everything here is advisory. Nothing fails a plan.

// UnsharedDep is a dependency between two tasks that declare files, sharing
// none of them.
type UnsharedDep struct {
	TaskID string
	Dep    string
	// The declared files on each side, for the reader to judge.
	Files    []string
	DepFiles []string
}

// WorstCase is the single task whose failure would cost the most.
type WorstCase struct {
	TaskID string
	Count  int
}

// DepAnalysis is what analyseDeps returns.
type DepAnalysis struct {
	// True when the plan is a strict linear chain: every task depends on
	// exactly its predecessor and nothing else.
	IsChain bool
	// Per task id: how many other tasks would be skipped if it blocked.
	Cascade map[string]int
	// The single task whose failure would cost the most, when any would.
	Worst *WorstCase
	// Dependencies where both tasks name files and the sets do not
	// intersect.
	Unshared []UnsharedDep
}

// normalizeFile is the TypeScript normalizeFile: trimmed with
// JavaScript's trim, backslashes as slashes, one leading "./" dropped, and
// lowered with JavaScript's toLowerCase.
func normalizeFile(path string) string {
	slashed := strings.ReplaceAll(jsstr.Trim(path), `\`, "/")
	return jsstr.ToLowerCase(strings.TrimPrefix(slashed, "./"))
}

// dependentsOf returns the task ids that would never run if id blocked: its
// transitive dependents.
func dependentsOf(id string, dependents map[string][]string) map[string]bool {
	out := map[string]bool{}
	queue := append([]string(nil), dependents[id]...)
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if out[next] {
			continue
		}
		out[next] = true
		queue = append(queue, dependents[next]...)
	}
	return out
}

// AnalyseDeps ports analyseDeps.
func AnalyseDeps(plan Plan) DepAnalysis {
	tasks := plan.Tasks
	ids := byID(tasks)

	dependents := map[string][]string{}
	for _, task := range tasks {
		for _, dep := range task.Deps {
			dependents[dep] = append(dependents[dep], task.ID)
		}
	}

	cascade := map[string]int{}
	// The Map's insertion order: first appearance of each id.
	var order []string
	for _, task := range tasks {
		if _, ok := cascade[task.ID]; !ok {
			order = append(order, task.ID)
		}
		cascade[task.ID] = len(dependentsOf(task.ID, dependents))
	}

	var worst *WorstCase
	for _, taskID := range order {
		count := cascade[taskID]
		if count > 0 && (worst == nil || count > worst.Count) {
			worst = &WorstCase{TaskID: taskID, Count: count}
		}
	}

	// Three is the shortest plan where a chain is a claim rather than a
	// coincidence: with two tasks, "the second needs the first" is ordinary.
	isChain := len(tasks) >= 3 && len(tasks[0].Deps) == 0
	for i := 1; isChain && i < len(tasks); i++ {
		if len(tasks[i].Deps) != 1 || tasks[i].Deps[0] != tasks[i-1].ID {
			isChain = false
		}
	}

	var unshared []UnsharedDep
	for _, task := range tasks {
		for _, dep := range task.Deps {
			depTask, ok := ids[dep]
			if !ok {
				continue
			}
			// No declared files on either side is no evidence, not evidence
			// of absence. `files` is advisory and plenty of good plans leave
			// it empty.
			if len(task.Files) == 0 || len(depTask.Files) == 0 {
				continue
			}
			theirs := map[string]bool{}
			for _, f := range depTask.Files {
				theirs[normalizeFile(f)] = true
			}
			shared := false
			for _, f := range task.Files {
				if theirs[normalizeFile(f)] {
					shared = true
					break
				}
			}
			if shared {
				continue
			}
			unshared = append(unshared, UnsharedDep{TaskID: task.ID, Dep: dep, Files: task.Files, DepFiles: depTask.Files})
		}
	}

	return DepAnalysis{IsChain: isChain, Cascade: cascade, Worst: worst, Unshared: unshared}
}

// FormatDepWarnings returns the advisory lines, or none when the graph has
// nothing to answer for. The TypeScript indent defaults to two spaces.
//
// Written as warnings in the same shape `validate` already uses for the
// config: a claim, then what it costs, then what to do about it.
func FormatDepWarnings(plan Plan, indent string) []string {
	analysis := AnalyseDeps(plan)
	lines := []string{}
	pad := indent + "          "

	if analysis.IsChain {
		lines = append(lines,
			indent+"warning:  this plan is a strict linear chain — every task depends on exactly",
			pad+"the one before it. Planners produce that shape by default and it is",
			pad+"rarely the real graph. It also has no slack: the first task to block",
			pad+"takes every task after it down with it, needed or not.",
			pad+"Read each `deps` and delete the ones that are not real.",
		)
	}

	if analysis.Worst != nil && analysis.Worst.Count > 1 && !analysis.IsChain {
		lines = append(lines,
			indent+"note:     "+analysis.Worst.TaskID+" carries the most — "+strconv.Itoa(analysis.Worst.Count)+" tasks would be skipped",
			pad+"if it blocked. Worth being sure they all really need it.",
		)
	}

	// Suppressed under a chain warning, which has already told the reader to
	// check every dependency in the plan.
	if len(analysis.Unshared) > 0 && !analysis.IsChain {
		noun := "ies connect tasks"
		if len(analysis.Unshared) == 1 {
			noun = "y connects tasks"
		}
		lines = append(lines, indent+"note:     "+strconv.Itoa(len(analysis.Unshared))+" dependenc"+noun+" that share no declared files:")
		// Bounded, and says so. A list long enough to scroll past is not read.
		shown := analysis.Unshared
		if len(shown) > 5 {
			shown = shown[:5]
		}
		for _, dep := range shown {
			lines = append(lines, pad+"  "+dep.TaskID+" <- "+dep.Dep+"   ("+strings.Join(dep.Files, ", ")+" vs "+strings.Join(dep.DepFiles, ", ")+")")
		}
		if len(analysis.Unshared) > len(shown) {
			lines = append(lines, pad+"  ... and "+strconv.Itoa(len(analysis.Unshared)-len(shown))+" more")
		}
		lines = append(lines,
			pad+"That can be legitimate — a task may import what an earlier one",
			pad+"wrote without touching its files — but it is where an invented",
			pad+"dependency shows up.",
		)
	}

	return lines
}
