package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/state"
)

// ADR 0331: a whole run at parallel 1 takes the machine-wide slot for its
// heavy gate, waits while another Kalfa process holds it, and journals the
// wait naming that holder's repository and gate.
func TestRunAtParallelOneTakesTheMachineGateSlot(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy(), "gates": []any{gate("suite", "echo ok")}}, []any{task("T1", "one")},
		newStub(writes(t, repo, "one.txt", "one")))
	slots := &process.MachineGateSlots{Dir: t.TempDir(), N: 1, Retry: 20 * time.Millisecond}
	h.runner.opts.MachineGateSlots = slots
	other, err := slots.TryAcquire(process.GateSlotHolder{
		PID: 4242, Repo: `C:\other\repo`, RunID: "other-run", TaskID: "X1", Gate: "suite",
	})
	if other == nil || err != nil {
		t.Fatalf("pre-hold: %v, %v", other, err)
	}
	path := filepath.Join(repo, ".kalfa", "journal.jsonl")
	released := make(chan struct{})
	go func() {
		defer close(released)
		defer other.Release()
		for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), `"machine_slot_wait"`) {
				return
			}
		}
	}()
	h.run(t)
	<-released

	if rec := h.store.Task("T1"); rec == nil || rec.Status != state.TaskDone {
		t.Fatalf("T1 = %+v", rec)
	}
	var seen []string
	var wait map[string]any
	for _, line := range strings.Split(strings.TrimSpace(readText(t, path)), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		typ, _ := ev["type"].(string)
		if strings.HasPrefix(typ, "machine_slot_") {
			seen = append(seen, typ)
			if typ == "machine_slot_wait" {
				wait = ev
			}
			if typ == "machine_slot_acquired" && ev["acquired"] != true {
				t.Fatalf("machine_slot_acquired = %v", ev)
			}
		}
	}
	if strings.Join(seen, ",") != "machine_slot_wait,machine_slot_acquired" {
		t.Fatalf("machine slot events = %v", seen)
	}
	heldBy, _ := wait["heldBy"].(string)
	if !strings.Contains(heldBy, `C:\other\repo`) || !strings.Contains(heldBy, "gate suite") || wait["taskId"] != "T1" {
		t.Fatalf("machine_slot_wait = %v", wait)
	}
	if line, ok := journal.Describe(wait); !ok || !strings.Contains(line, `held by gate suite of task X1 in C:\other\repo`) {
		t.Fatalf("described as %q", line)
	}
	waits, err := journal.MachineSlotWaits(path, "testrun")
	if err != nil || len(waits) != 0 {
		t.Fatalf("open waits = %v, %v", waits, err)
	}
	// The gate gave the slot back.
	if s, _ := slots.TryAcquire(process.GateSlotHolder{}); s == nil {
		t.Fatal("the run kept the slot")
	} else {
		s.Release()
	}
}
