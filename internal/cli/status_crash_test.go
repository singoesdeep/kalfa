package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// docs/HANDOFF.md H3 (ADR 0318): a chain that is not ended and recorded no
// stop, while no live process holds its lock, crashed, and status says so
// instead of showing it running.
func TestStatusReportsACrashedChain(t *testing.T) {
	chainRepo := func(t *testing.T) string {
		t.Helper()
		dir := statusRepo(t)
		round := `{"runId":"` + statusRunID + `","branch":"kalfa/x","startPoint":"` + strings.Repeat("a", 40) + `","worktree":"C:/w",` +
			`"status":"running","costUsd":0,"done":0,"blocked":[],"protected":[],"raised":0,"fixed":0,"rejected":0,` +
			`"open":{"blocker":0,"major":0,"minor":0},"openAtThreshold":0,"openIds":[]}`
		writeFile(t, filepath.Join(dir, ".kalfa", "auto", statusRunID+".json"), `{"chainId":"`+statusRunID+`",`+
			`"startedAt":"2026-12-01T12:00:00.000Z","settings":{"fix_severity":"major","max_rounds":3,"stall_rounds":2,"max_cost_usd":null},`+
			`"maxFindingsPerTask":5,"branchTemplate":"kalfa/{runId}","baseCommit":"`+strings.Repeat("a", 40)+`",`+
			`"runs":[`+round+`],"residual":[],"phase":"run","planPath":"kalfa.plan.json"}`)
		return dir
	}
	lockFor := func(t *testing.T, dir string, pid int) {
		t.Helper()
		writeFile(t, lockPathOf(dir), `{"pid":`+strconv.Itoa(pid)+`,"runId":"`+statusRunID+`","startedAt":"2026-12-01T12:28:08.421Z","command":"kalfa auto"}`)
	}
	crashed := "chain " + statusRunID + " stopped without ending (process gone); resume with kalfa auto --resume\n"
	alive := func(pid int) bool { return pid == 4242 }

	for _, tc := range []struct {
		name string
		lock func(t *testing.T, dir string)
	}{
		{"with a dead pid in the lock", func(t *testing.T, dir string) { lockFor(t, dir, 999999) }},
		{"with no lock", func(t *testing.T, dir string) {
			if err := os.Remove(lockPathOf(dir)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := chainRepo(t)
			tc.lock(t, dir)
			code, out := runStatus(t, dir, alive, false)
			if code != 0 || !strings.HasSuffix(out, crashed) {
				t.Errorf("code %d, output does not end in %q:\n%s", code, crashed, out)
			}
			if strings.Contains(out, "autopilot "+statusRunID+" · round") {
				t.Errorf("a crashed chain is shown as going:\n%s", out)
			}
			_, js := runStatus(t, dir, alive, true)
			autopilot := parseJSONObject(t, js)["autopilot"]
			want := map[string]any{"chainId": statusRunID, "round": 0.0, "maxRounds": 3.0, "phase": "run", "crashed": true}
			if !reflect.DeepEqual(autopilot, want) {
				t.Errorf("autopilot = %v, want %v", autopilot, want)
			}
		})
	}

	t.Run("a live process holding the lock is not a crash", func(t *testing.T) {
		dir := chainRepo(t)
		lockFor(t, dir, 4242)
		_, out := runStatus(t, dir, alive, false)
		if strings.Contains(out, "stopped without ending") ||
			!strings.HasSuffix(out, "autopilot "+statusRunID+" · round 0 of at most 3 · run\n") {
			t.Errorf("output:\n%s", out)
		}
		_, js := runStatus(t, dir, alive, true)
		if _, ok := parseJSONObject(t, js)["autopilot"].(map[string]any)["crashed"]; ok {
			t.Error("--json says crashed for a held chain")
		}
	})
}

// The queue equivalent: an unfinished queue with no recorded stop whose
// owner file is missing or names a dead pid.
func TestStatusReportsACrashedQueue(t *testing.T) {
	never := func(int) bool { return false }
	want := "queue 20261207-120000 stopped without ending (process gone); resume with kalfa auto --queue --resume\n"
	for _, owned := range []bool{false, true} {
		dir := statusRepo(t)
		fabricateQueue(t, dir, nil)
		if owned {
			holdQueue(t, dir, "20261207-120000", queueOwnerPid)
		}
		_, out := runStatus(t, dir, never, false)
		if !strings.HasSuffix(out, want) {
			t.Errorf("owner file %v: output does not end in %q:\n%s", owned, want, out)
		}
		_, js := runStatus(t, dir, never, true)
		if crashed := parseJSONObject(t, js)["queue"].(map[string]any)["crashed"]; crashed != true {
			t.Errorf("owner file %v: queue.crashed = %v", owned, crashed)
		}
	}
}
