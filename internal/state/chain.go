package state

import "path/filepath"

// ChainCost is what a run's ancestors spent, for policy.max_chain_cost_usd
// (SPEC W6): the AncestorCost interface of src/state/chain.ts, renamed
// because AncestorCost is the function that computes it.
//
// A run's chain is the run itself plus every ancestor reached by following
// parentRunId. An ancestor's state is read from the copy kept in its run
// directory, .kalfa/runs/<id>/state.json (ADR 0014), which StateStore writes
// as soon as a new run replaces it in .kalfa/state.json. An ancestor whose
// state is missing or unreadable counts as $0, and the walk stops there: its
// own parent is unknown.
type ChainCost struct {
	// CostUsd is the recorded spend of every ancestor that could be read.
	CostUsd float64
	// Found is the ancestors whose state was read, nearest first.
	Found []string
	// Missing is the ancestors that were named but could not be read,
	// counted as $0.
	Missing []string
}

// RecordCostUsd is the recorded spend of a run: every task's plus every
// replan's. As in the TypeScript, the task costs are summed from 0 in
// Object.values order, the replan costs are summed from 0 separately, and
// the two sums are added, so the floating-point result is the same.
func RecordCostUsd(record *RunRecord) float64 {
	tasks := 0.0
	for _, t := range record.Tasks.Values() {
		tasks += t.CostUsd
	}
	replans := 0.0
	for _, r := range record.Replans {
		replans += r.CostUsd
	}
	return tasks + replans
}

// ReadAncestorState is a run's state from <stateDir>/runs/<runID>/state.json,
// or nil when none can be read: absent, unreadable, too new, or naming a
// different run. An empty stateDir means ".kalfa".
func ReadAncestorState(cwd, runID, stateDir string) *RunRecord {
	if stateDir == "" {
		stateDir = StateDir
	}
	loaded, err := ReadStateFile(filepath.Join(cwd, stateDir, "runs", runID, "state.json"))
	if err != nil || loaded == nil || loaded.Record.RunID != runID {
		// Unreadable or too new: counted as missing.
		return nil
	}
	return &loaded.Record
}

// AncestorCost walks parentRunId from parentRunID upwards, adding up what each
// ancestor spent. An empty parentRunID is no parent. An empty stateDir means
// ".kalfa".
func AncestorCost(cwd, parentRunID, stateDir string) ChainCost {
	result := ChainCost{Found: []string{}, Missing: []string{}}
	seen := map[string]bool{}
	next := parentRunID
	// The set only guards against a chain that loops back on itself.
	for next != "" && !seen[next] {
		seen[next] = true
		record := ReadAncestorState(cwd, next, stateDir)
		if record == nil {
			result.Missing = append(result.Missing, next)
			break
		}
		result.Found = append(result.Found, next)
		result.CostUsd += RecordCostUsd(record)
		next = ""
		if record.ParentRunID != nil {
			next = *record.ParentRunID
		}
	}
	return result
}
