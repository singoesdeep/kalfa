package cli

import (
	"testing"

	"github.com/singoesdeep/kalfa/internal/runner"
)

// A held gate prints why it is held: the wait used to be in the journal only,
// and a run waiting on another Kalfa process looked like a hang.
func TestRendererShowsWaits(t *testing.T) {
	out := collect([]runner.Event{
		ev("machine_slot_wait", "taskId", "T1", "attempt", 1, "phase", "gate", "name", "test", "slots", 1,
			"heldBy", "gate test of task G3 in C:\\usta (run R, pid 42)"),
		ev("machine_slot_acquired", "taskId", "T1", "attempt", 1, "phase", "gate", "name", "test",
			"waitedMs", 29006, "acquired", true),
		ev("gate_slot_wait", "taskId", "T1", "attempt", 1, "phase", "gate", "name", "vet", "inUse", 1, "slots", 1),
		ev("load_wait", "taskId", "T1", "attempt", 1, "kind", "gate", "name", "test",
			"reason", "free memory 1000 MB is below 4000 MB"),
		ev("load_admitted", "taskId", "T1", "attempt", 1, "kind", "gate", "name", "test", "waitedMs", 300000,
			"admitted", true, "underLoad", true, "reason", "free memory 1000 MB is below 4000 MB"),
	}, false, false)
	mustContain(t, out, "waiting for the machine-wide gate slot for test — held by gate test of task G3 in C:\\usta (run R, pid 42)")
	mustContain(t, out, "got the machine-wide gate slot for test after 29.0s")
	mustContain(t, out, "waiting for a gate slot for vet — 1 of 1 in use")
	mustContain(t, out, "gate test waits for the machine: free memory 1000 MB is below 4000 MB")
	mustContain(t, out, "gate test started under load after 300.0s")

	quiet := collect([]runner.Event{
		ev("load_admitted", "taskId", "T1", "attempt", 1, "kind", "gate", "name", "test", "waitedMs", 2000, "admitted", true),
	}, false, false)
	if quiet != "" {
		t.Errorf("an ordinary admission printed %q", quiet)
	}
}
