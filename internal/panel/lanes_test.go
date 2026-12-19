package panel

import (
	"strings"
	"testing"
)

// A live parallel run in the panel's status data (ADR 0329): the overview
// serves the run as live with every lane's task running in its own
// worktree, and the journal serves the waits for a gate slot (ADR 0312) and
// for the machine (ADR 0314) described as `kalfa status --watch` prints
// them. The fixture is a parallel: 2 run with R1 and R5 running in lanes.
func TestPanelDataShowsTheLanesOfARunningParallelRun(t *testing.T) {
	t.Parallel()
	f := fabricate(t)
	appendText(t, f.journal,
		eventLine(t, "runId", repoRunID, "type", "gate_slot_wait", "taskId", "R1", "attempt", 1, "name", "test", "inUse", 1, "slots", 1)+
			eventLine(t, "runId", repoRunID, "type", "load_wait", "taskId", "R5", "kind", "lane",
				"freeMb", 900, "totalMb", 16000, "minFreeMb", 4000, "maxCpuBusy", 0.9, "reason", "free memory 900 MB is below 4000 MB")+
			// ADR 0331: a wait for the machine-wide slot names its holder.
			eventLine(t, "runId", repoRunID, "type", "machine_slot_wait", "taskId", "R5", "attempt", 1, "name", "test",
				"slots", 1, "heldBy", "gate suite of task X1 in /home/u/other (run other-run, pid 4242)"))
	p := startPanel(t, f.cwd, DataDeps{IsAlive: func(pid int) bool { return pid == 999999 }})

	overview := p.get("/api/overview").body
	wantEqual(t, at(overview, "live"), true, "live")
	wantEqual(t, at(overview, "run", "parallel"), float64(2), "run.parallel")
	wantEqual(t, at(overview, "counts", "running"), float64(2), "counts.running")
	for _, id := range []string{"R1", "R5"} {
		wantEqual(t, at(overview, "run", "tasks", id, "status"), "running", id+" status")
		wantEqual(t, at(overview, "run", "tasks", id, "worktree"),
			`C:\work\.kalfa-worktrees\tohum\20261201-152808.tasks\`+id+"-1", id+" worktree")
	}

	events, _ := at(p.get("/api/journal").body, "events").([]any)
	var described []string
	for _, e := range events {
		if d, ok := at(e, "description").(string); ok {
			described = append(described, d)
		}
	}
	all := strings.Join(described, "\n")
	for _, want := range []string{
		"waiting for a gate slot for test — 1 of 1 in use",
		"waits for the machine: free memory 900 MB is below 4000 MB",
		"waiting for a machine-wide gate slot for test — held by gate suite of task X1 in /home/u/other (run other-run, pid 4242)",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("journal descriptions do not contain %q:\n%s", want, all)
		}
	}
}
