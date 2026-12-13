package runner

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/types"
)

// envRecorder is an invoker that keeps the Env of each invocation.
type envRecorder struct {
	envs [][]string
}

func (e *envRecorder) Provider() string { return "claude" }
func (e *envRecorder) Label() string    { return "env" }
func (e *envRecorder) Invoke(_ context.Context, _ string, opts agents.InvokeOptions) (types.AgentRun, error) {
	e.envs = append(e.envs, opts.Env)
	return okRun(), nil
}

// HANDOFF H3c (ADR 0312): the runner's lane for the gates waits on the
// run's one pool of policy.gate_slots, journals the wait so `kalfa status`
// can show it, and gives agents the lane environment only above parallel 1.
// The lane is driven here directly, as the lane host drives it, so the
// slot wait can be observed without running a whole parallel run.
func TestRunnerGateLane(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	h := harness(t, repo, map[string]any{"policy": policy("gate_slots", 2)}, []any{task("T1", "one")}, newStub(ok))
	r := h.runner
	r.ctx = context.Background()
	r.providerWait = r.newProviderWait(r.ctx)
	if r.gateSlots == nil || r.gateSlots.Size() != 2 {
		t.Fatalf("gate slots = %v", r.gateSlots)
	}

	t.Run("parallel 1 adds no environment", func(t *testing.T) {
		rec := &envRecorder{}
		r.parallel = 1
		if _, err := r.providerInvoker(rec, "T1").Invoke(r.ctx, "p", agents.InvokeOptions{}); err != nil {
			t.Fatal(err)
		}
		if len(rec.envs) != 1 || rec.envs[0] != nil {
			t.Fatalf("envs = %q", rec.envs)
		}
	})

	r.parallel = 2
	t.Run("parallel 2 gives every agent KALFA_LANES", func(t *testing.T) {
		rec := &envRecorder{}
		if _, err := r.providerInvoker(rec, "T1").Invoke(r.ctx, "p", agents.InvokeOptions{}); err != nil {
			t.Fatal(err)
		}
		if len(rec.envs) != 1 || len(rec.envs[0]) == 0 || rec.envs[0][0] != "KALFA_LANES=2" {
			t.Fatalf("envs = %q", rec.envs)
		}
	})

	t.Run("a wait for the slot is journalled and ends when it is released", func(t *testing.T) {
		// Both slots held: the heavy gate has to wait.
		for range 2 {
			if !r.gateSlots.TryAcquire() {
				t.Fatal("no free slot")
			}
		}
		var observerErr error
		lane := r.gateLane("T1", 1, &observerErr)
		// Released 300ms after the heavy gate starts waiting, however long
		// the light gate before it took.
		onWait := lane.OnSlotWait
		lane.OnSlotWait = func(g config.Gate, inUse, size int) {
			onWait(g, inUse, size)
			time.AfterFunc(300*time.Millisecond, r.gateSlots.Release)
		}
		g := config.Gate{Name: "light", Run: "echo hi", Required: true, TimeoutMs: 30_000, MaxOutputChars: 6000}
		light := false
		g.Heavy = &light
		heavy := g
		heavy.Name, heavy.Heavy = "heavy", nil
		path := filepath.Join(repo, ".kalfa", "journal.jsonl")
		// The light gate runs while the slot is held, and writes no wait.
		if res := gatesRun(r, lane, g); !res.Ok {
			t.Fatalf("light gate: %s", res.Output)
		}
		if res := gatesRun(r, lane, heavy); !res.Ok {
			t.Fatalf("heavy gate: %s", res.Output)
		}
		if observerErr != nil {
			t.Fatal(observerErr)
		}
		var seen []string
		var acquired map[string]any
		for _, line := range strings.Split(strings.TrimSpace(readText(t, path)), "\n") {
			var ev map[string]any
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatal(err)
			}
			typ, _ := ev["type"].(string)
			if strings.HasPrefix(typ, "gate_slot_") {
				seen = append(seen, typ+":"+ev["name"].(string))
				if typ == "gate_slot_acquired" {
					acquired = ev
				}
			}
		}
		if strings.Join(seen, ",") != "gate_slot_wait:heavy,gate_slot_acquired:heavy" {
			t.Fatalf("slot events = %v", seen)
		}
		if acquired["acquired"] != true || acquired["waitedMs"].(float64) <= 0 || acquired["taskId"] != "T1" {
			t.Fatalf("gate_slot_acquired = %v", acquired)
		}
		waits, err := journal.SlotWaits(path, "testrun")
		if err != nil || len(waits) != 0 {
			t.Fatalf("open waits = %v, %v", waits, err)
		}
	})
}

func gatesRun(r *Runner, lane gates.Lane, g config.Gate) types.GateResult {
	return gates.RunGatesIn(r.ctx, []config.Gate{g}, r.workDir, nil, lane)[0]
}
