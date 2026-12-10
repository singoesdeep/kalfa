package cli

import (
	"strings"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// freshRunNote is freshRunNote (src/cli/run-note.ts): what a fresh run says
// about the run before it.
//
// It used to say "already completed N task(s) ... will redo them" whatever
// the plan was — including for a brand-new plan with not one task in common,
// which redoes nothing. Only a task id present in both, and done before, is
// work this run will redo.
//
// parentRunID is the run the plan follows up, when it has one: the caller
// passes the plan's parentRunId (see ADR 0004). Nil is undefined.
func freshRunNote(previous *state.RunRecord, p plan.Plan, parentRunID *string) string {
	planIDs := make(map[string]bool, len(p.Tasks))
	for _, t := range p.Tasks {
		planIDs[t.ID] = true
	}
	var redo []string
	for _, t := range previous.Tasks.Values() {
		if t.Status == state.TaskDone && planIDs[t.ID] {
			redo = append(redo, t.ID)
		}
	}
	overlap := false
	for _, id := range previous.Tasks.Keys() {
		if planIDs[id] {
			overlap = true
			break
		}
	}
	followUp := parentRunID != nil && *parentRunID == previous.RunID

	var lines []string
	if followUp {
		lines = append(lines, "note: this plan is a follow-up of run "+previous.RunID+". This is a fresh run.")
	} else if !overlap {
		lines = append(lines,
			"note: this is a new plan with no tasks overlapping the previous run "+previous.RunID+". "+
				"This is a fresh run; nothing will be redone.")
	}
	if len(redo) > 0 {
		lines = append(lines,
			"note: run "+previous.RunID+" already completed "+validation.FormatNumber(float64(len(redo)))+
				" task(s) that are also in this plan ("+strings.Join(redo, ", ")+"). This is a fresh run and will redo them.")
	} else if overlap && !followUp {
		lines = append(lines,
			"note: run "+previous.RunID+" shares task ids with this plan but completed none of them. "+
				"This is a fresh run; nothing will be redone.")
	}
	return strings.Join(lines, "\n") + "\n\n"
}
