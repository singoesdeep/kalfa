package stop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/state"
)

// Port of tests/stop.test.ts. Every liveness check, kill and clock here is
// injected. The fixture lock names pid 45632, a real number that may belong
// to an unrelated process on this machine: nothing here may signal or inspect
// it. No test uses RealEffects or a SystemTreeKill without injected effects.

const (
	runID = "20261201-152808"
	pid   = 45632
)

var (
	fixed    = time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	fixtures = filepath.Join("..", "..", "..", "testdata", "fixtures", "state")
)

type fixture struct{ dir string }

func (f fixture) statePath() string { return filepath.Join(f.dir, ".kalfa", "state.json") }
func (f fixture) lockPath() string  { return filepath.Join(f.dir, ".kalfa", "run.lock") }

func (f fixture) journalEvents(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, ".kalfa", "journal.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return []map[string]any{}
	}
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// setup is the beforeEach: a temp git repository with a real .kalfa/ holding
// the interrupted run's state and the stale lock.
func setup(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if _, err := state.EnsureStateDir(dir, ".kalfa"); err != nil {
		t.Fatal(err)
	}
	f := fixture{dir: dir}
	copyFile(t, filepath.Join(fixtures, "interrupted-run.state.json"), f.statePath())
	copyFile(t, filepath.Join(fixtures, "stale.run.lock"), f.lockPath())
	return f
}

type funcKill func(pid int) error

func (k funcKill) Kill(pid int) error { return k(pid) }

// fakeProcess is a fake process table: Kill marks the pid dead unless told
// otherwise.
type fakeProc struct {
	treeKill TreeKill
	isAlive  func(int) bool
	killed   []int
	checked  []int
}

func fakeProcess(survives bool, onKill func()) *fakeProc {
	p := &fakeProc{}
	alive := true
	p.treeKill = funcKill(func(pid int) error {
		p.killed = append(p.killed, pid)
		if onKill != nil {
			onKill()
		}
		if !survives {
			alive = false
		}
		return nil
	})
	p.isAlive = func(q int) bool {
		p.checked = append(p.checked, q)
		return q == pid && alive
	}
	return p
}

type stopResult struct {
	code   int
	out    string
	sleeps []int
}

func (f fixture) stop(t *testing.T, treeKill TreeKill, isAlive func(int) bool, confirmAttempts int) stopResult {
	t.Helper()
	var out strings.Builder
	var sleeps []int
	code, err := StopRun(Options{
		Cwd:             f.dir,
		TreeKill:        treeKill,
		IsAlive:         isAlive,
		Now:             func() time.Time { return fixed },
		Sleep:           func(ms int) { sleeps = append(sleeps, ms) },
		Write:           func(text string) { out.WriteString(text) },
		ConfirmAttempts: confirmAttempts,
	})
	if err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	return stopResult{code: code, out: out.String(), sleeps: sleeps}
}

func mustContain(t *testing.T, out, want string) {
	t.Helper()
	if !strings.Contains(out, want) {
		t.Errorf("output %q does not contain %q", out, want)
	}
}

func mustNotContain(t *testing.T, out, unwanted string) {
	t.Helper()
	if strings.Contains(out, unwanted) {
		t.Errorf("output %q contains %q", out, unwanted)
	}
}

// matchObject is toMatchObject for the flat fields the tests check.
func matchObject(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for key, value := range want {
		w, _ := json.Marshal(value)
		g, _ := json.Marshal(got[key])
		if _, ok := got[key]; !ok || string(w) != string(g) {
			t.Errorf("event %s = %s, want %s (event %v)", key, g, w, got)
		}
	}
}

func finishedAtUnset(t *testing.T, f fixture) {
	t.Helper()
	run, err := state.ReadRunRecord(f.dir, "")
	if err != nil || run == nil {
		t.Fatalf("ReadRunRecord: %v %v", run, err)
	}
	if run.RunID != runID {
		t.Errorf("runId %q", run.RunID)
	}
	if run.FinishedAt != nil {
		t.Errorf("finishedAt was set: %v", *run.FinishedAt)
	}
}

func neverKill(t *testing.T) TreeKill {
	return funcKill(func(int) error {
		t.Error("the tree kill ran")
		return nil
	})
}

func TestStopWithNothingRunning(t *testing.T) {
	t.Run("with no lock, says nothing is running, exits 0 and kills nothing", func(t *testing.T) {
		f := setup(t)
		if err := os.Remove(f.lockPath()); err != nil {
			t.Fatal(err)
		}
		p := fakeProcess(false, nil)
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		if want := "nothing is running: no run lock in this repository\n"; r.out != want {
			t.Errorf("output %q, want %q", r.out, want)
		}
		if len(p.killed) != 0 {
			t.Errorf("killed %v", p.killed)
		}
		if events := f.journalEvents(t); len(events) != 0 {
			t.Errorf("journal %v", events)
		}
	})

	t.Run("with a dead pid, says so, exits 0, kills nothing and leaves the lock and state alone", func(t *testing.T) {
		f := setup(t)
		before := readText(t, f.statePath())
		var kills []int
		r := f.stop(t, funcKill(func(p int) error { kills = append(kills, p); return nil }), func(int) bool { return false }, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		want := "nothing is running: run 20261201-152808's lock names pid 45632, which is not alive\n" +
			"resume with: kalfa run --run-id 20261201-152808\n"
		if r.out != want {
			t.Errorf("output %q, want %q", r.out, want)
		}
		if len(kills) != 0 {
			t.Errorf("killed %v", kills)
		}
		if !exists(f.lockPath()) {
			t.Error("the lock was removed")
		}
		if readText(t, f.statePath()) != before {
			t.Error("the state changed")
		}
		if events := f.journalEvents(t); len(events) != 0 {
			t.Errorf("journal %v", events)
		}
	})
}

func TestStopWithALiveRun(t *testing.T) {
	t.Run("tree-kills the lock pid, journals run_stopped, removes the lock and keeps finishedAt unset", func(t *testing.T) {
		f := setup(t)
		p := fakeProcess(false, nil)
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		if !reflect.DeepEqual(p.killed, []int{pid}) {
			t.Errorf("killed %v", p.killed)
		}
		for _, c := range p.checked {
			if c != pid {
				t.Errorf("checked pid %d", c)
			}
		}
		if exists(f.lockPath()) {
			t.Error("the lock was left")
		}
		events := f.journalEvents(t)
		if len(events) != 1 {
			t.Fatalf("journal %v", events)
		}
		matchObject(t, events[0], map[string]any{
			"type":          "run_stopped",
			"runId":         runID,
			"at":            "2026-12-02T08:00:00.000Z",
			"pid":           pid,
			"confirmedDead": true,
			"lockRemoved":   true,
			"interrupted":   []string{"R1", "R5"},
		})
		if _, ok := events[0]["killError"]; ok {
			t.Error("killError journalled without a kill error")
		}
		finishedAtUnset(t, f)
		want := "stopped run 20261201-152808 (pid 45632)\n" +
			"lock removed\n" +
			"2 task(s) interrupted: R1, R5\n" +
			"resume with: kalfa run --run-id 20261201-152808\n"
		if r.out != want {
			t.Errorf("output %q, want %q", r.out, want)
		}
	})

	t.Run("leaves the lock and says so when the pid survives the kill, and exits non-zero", func(t *testing.T) {
		f := setup(t)
		p := fakeProcess(true, nil)
		r := f.stop(t, p.treeKill, p.isAlive, 3)
		if r.code != 1 {
			t.Errorf("code %d", r.code)
		}
		if !reflect.DeepEqual(p.killed, []int{pid}) {
			t.Errorf("killed %v", p.killed)
		}
		if len(r.sleeps) != 2 {
			t.Errorf("sleeps %v", r.sleeps)
		}
		if !exists(f.lockPath()) {
			t.Error("the lock was removed")
		}
		mustContain(t, r.out, "could not stop run "+runID)
		mustNotContain(t, r.out, "stopped run")
		mustContain(t, r.out, "still alive")
		mustContain(t, r.out, "left in place")
		mustContain(t, r.out, "kalfa run --run-id "+runID)
		matchObject(t, f.journalEvents(t)[0], map[string]any{"type": "run_stopped", "confirmedDead": false, "lockRemoved": false})
		finishedAtUnset(t, f)
	})

	t.Run("confirms death on a later re-check and then removes the lock", func(t *testing.T) {
		f := setup(t)
		checks := 0
		var kills []int
		r := f.stop(t,
			funcKill(func(p int) error { kills = append(kills, p); return nil }),
			// Alive at the start, and for the first re-check after the kill.
			func(int) bool { checks++; return checks <= 2 }, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		if !reflect.DeepEqual(kills, []int{pid}) {
			t.Errorf("killed %v", kills)
		}
		if exists(f.lockPath()) {
			t.Error("the lock was left")
		}
	})

	t.Run("leaves the lock when another run took it over during the stop", func(t *testing.T) {
		f := setup(t)
		p := fakeProcess(false, func() {
			writeText(t, f.lockPath(), `{"pid":45632,"runId":"other-run","startedAt":"2026-12-02T08:00:00.000Z","command":"kalfa run"}`)
		})
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		if !exists(f.lockPath()) {
			t.Fatal("the lock was removed")
		}
		var lock map[string]any
		if err := json.Unmarshal([]byte(readText(t, f.lockPath())), &lock); err != nil || lock["runId"] != "other-run" {
			t.Errorf("lock %v %v", lock, err)
		}
		mustContain(t, r.out, "lock changed")
		mustContain(t, r.out, "left in place")
		matchObject(t, f.journalEvents(t)[0], map[string]any{"confirmedDead": true, "lockRemoved": false})
	})

	t.Run("says the lock was already released when the runner removed it on its way out", func(t *testing.T) {
		f := setup(t)
		p := fakeProcess(false, func() {
			if err := os.Remove(f.lockPath()); err != nil {
				t.Error(err)
			}
		})
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		mustContain(t, r.out, "lock was already released")
		mustNotContain(t, r.out, "left in place")
		matchObject(t, f.journalEvents(t)[0], map[string]any{"confirmedDead": true, "lockRemoved": false})
	})

	t.Run("leaves the lock when its pid changed during the stop", func(t *testing.T) {
		f := setup(t)
		p := fakeProcess(false, func() {
			writeText(t, f.lockPath(), `{"pid":999999,"runId":"20261201-152808","startedAt":"2026-12-02T08:00:00.000Z","command":"kalfa run"}`)
		})
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		if !exists(f.lockPath()) {
			t.Error("the lock was removed")
		}
		mustContain(t, r.out, "left in place")
	})

	t.Run("still re-checks, journals and reports when the tree kill throws", func(t *testing.T) {
		f := setup(t)
		r := f.stop(t, funcKill(func(int) error { return errors.New("access denied") }), func(int) bool { return true }, 1)
		if r.code != 1 {
			t.Errorf("code %d", r.code)
		}
		mustContain(t, r.out, "access denied")
		if !exists(f.lockPath()) {
			t.Error("the lock was removed")
		}
		matchObject(t, f.journalEvents(t)[0], map[string]any{"type": "run_stopped", "killError": "access denied"})
	})

	t.Run("exits non-zero and says so when the runner died but the tree kill was incomplete", func(t *testing.T) {
		f := setup(t)
		alive := true
		r := f.stop(t, funcKill(func(int) error {
			alive = false
			return &TreeKillError{Failures: []string{"SIGKILL to pid 7 failed: EPERM"}}
		}), func(int) bool { return alive }, 0)
		if r.code != 1 {
			t.Errorf("code %d", r.code)
		}
		want := "stopped run 20261201-152808 (pid 45632)\n" +
			"the tree kill did not fully succeed, so some processes may still be running: tree kill incomplete: SIGKILL to pid 7 failed: EPERM\n" +
			"lock removed\n" +
			"2 task(s) interrupted: R1, R5\n" +
			"resume with: kalfa run --run-id 20261201-152808\n"
		if r.out != want {
			t.Errorf("output %q, want %q", r.out, want)
		}
		// Lock cleanup follows the root's confirmed death alone.
		if exists(f.lockPath()) {
			t.Error("the lock was left")
		}
		matchObject(t, f.journalEvents(t)[0], map[string]any{
			"type":          "run_stopped",
			"confirmedDead": true,
			"lockRemoved":   true,
			"killError":     "tree kill incomplete: SIGKILL to pid 7 failed: EPERM",
		})
		finishedAtUnset(t, f)
	})

	t.Run("reports the interrupted count as unknown when there is no state for the run", func(t *testing.T) {
		f := setup(t)
		if err := os.Remove(f.statePath()); err != nil {
			t.Fatal(err)
		}
		p := fakeProcess(false, nil)
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		mustContain(t, r.out, "interrupted tasks: unknown")
		mustContain(t, r.out, "kalfa run --run-id "+runID)
		matchObject(t, f.journalEvents(t)[0], map[string]any{"interrupted": []string{}})
	})

	t.Run("counts zero interrupted tasks when none is running", func(t *testing.T) {
		f := setup(t)
		var doc map[string]any
		if err := json.Unmarshal([]byte(readText(t, f.statePath())), &doc); err != nil {
			t.Fatal(err)
		}
		for _, task := range doc["tasks"].(map[string]any) {
			if m := task.(map[string]any); m["status"] == "running" {
				m["status"] = "pending"
			}
		}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		writeText(t, f.statePath(), string(data))
		p := fakeProcess(false, nil)
		r := f.stop(t, p.treeKill, p.isAlive, 0)
		mustContain(t, r.out, "0 task(s) interrupted\n")
	})
}

func autoLock(t *testing.T, f fixture) state.LockInfo {
	t.Helper()
	info := state.LockInfo{Pid: pid, RunID: runID, StartedAt: "2026-12-01T12:28:08.421Z", Command: "kalfa auto"}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, f.lockPath(), string(data))
	return info
}

const endedChain = `{
  "chainId": "20261201-152808",
  "startedAt": "2026-12-01T12:28:08.421Z",
  "settings": { "fix_severity": "major", "max_rounds": 6, "stall_rounds": 2, "max_cost_usd": null },
  "maxFindingsPerTask": 5,
  "branchTemplate": "kalfa/{runId}",
  "baseCommit": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "planPath": "kalfa.plan.json",
  "runs": [{
    "runId": "20261201-152808",
    "branch": "kalfa/20261201-152808",
    "startPoint": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "worktree": "WT",
    "status": "finished",
    "costUsd": 0,
    "done": 1,
    "blocked": [],
    "protected": [],
    "raised": 0,
    "fixed": 0,
    "rejected": 0,
    "open": { "blocker": 0, "major": 0, "minor": 0 },
    "openAtThreshold": 0,
    "openIds": []
  }],
  "residual": [],
  "phase": "ended",
  "endReason": "converged"
}
`

func TestStopWithAStaleAutopilotLock(t *testing.T) {
	t.Run("does not suggest resuming a chain whose dead owner recorded no interruption", func(t *testing.T) {
		// Autopilot saved a terminal result and died without releasing its
		// lock: no stop was ever acknowledged, so there is nothing to resume.
		f := setup(t)
		autoLock(t, f)
		worktree, _ := json.Marshal(filepath.Join(f.dir, "wt"))
		chainFile := filepath.Join(state.AutoDir(f.dir), runID+".json")
		if err := os.MkdirAll(filepath.Dir(chainFile), 0o755); err != nil {
			t.Fatal(err)
		}
		writeText(t, chainFile, strings.Replace(endedChain, `"WT"`, string(worktree), 1))
		before, err := state.ReadChains(f.dir, ".kalfa")
		if err != nil || len(before) != 1 || before[0].Phase != "ended" {
			t.Fatalf("ReadChains: %v %v", before, err)
		}
		beforeText := readText(t, chainFile)
		var kills []int
		r := f.stop(t, funcKill(func(p int) error { kills = append(kills, p); return nil }), func(int) bool { return false }, 0)
		if r.code != 1 {
			t.Errorf("code %d", r.code)
		}
		want := "stale lock: autopilot run 20261201-152808's lock names pid 45632, which is not alive, " +
			"and it recorded no interruption: the chain may have ended, or its checkpoint may not have been saved\n" +
			"see: kalfa status\n"
		if r.out != want {
			t.Errorf("output %q, want %q", r.out, want)
		}
		mustNotContain(t, r.out, "resume with")
		if len(kills) != 0 {
			t.Errorf("killed %v", kills)
		}
		if !exists(f.lockPath()) {
			t.Error("the lock was removed")
		}
		if events := f.journalEvents(t); len(events) != 0 {
			t.Errorf("journal %v", events)
		}
		after, err := state.ReadChains(f.dir, ".kalfa")
		if err != nil || !reflect.DeepEqual(after, before) || readText(t, chainFile) != beforeText {
			t.Errorf("the chain changed: %v %v", after, err)
		}
	})

	t.Run("suggests resuming when the dead owner acknowledged a stop before leaving its lock", func(t *testing.T) {
		f := setup(t)
		info := autoLock(t, f)
		if err := auto.RequestAutoStop(f.dir, ".kalfa", info, fixed); err != nil {
			t.Fatal(err)
		}
		watch := auto.WatchAutoStop(context.Background(), f.dir, ".kalfa", info)
		watch.Close(true)
		r := f.stop(t, funcKill(func(int) error {
			t.Error("a dead owner is never tree-killed")
			return nil
		}), func(int) bool { return false }, 0)
		if r.code != 0 {
			t.Errorf("code %d", r.code)
		}
		want := "nothing is running: autopilot (pid 45632) recorded an interruption but left its lock behind\n" +
			"resume with: kalfa auto --resume\n"
		if r.out != want {
			t.Errorf("output %q, want %q", r.out, want)
		}
		mustNotContain(t, r.out, "stale lock")
	})
}

func TestStopWithALiveAutopilotOwner(t *testing.T) {
	t.Run("reports the saved checkpoint to every stop waiting on the same owner", func(t *testing.T) {
		f := setup(t)
		if err := os.Remove(f.lockPath()); err != nil {
			t.Fatal(err)
		}
		lock, err := state.AcquireLock(f.dir, state.AcquireOptions{RunID: runID, Command: "kalfa auto"})
		if err != nil {
			t.Fatal(err)
		}
		watch := auto.WatchAutoStop(context.Background(), f.dir, ".kalfa", lock.Info())
		defer func() {
			watch.Close(false)
			lock.Release()
		}()

		// Both callers have requested a stop before the owner saves its
		// interruption and releases: each one's first sleep waits at this
		// barrier, and the second to arrive releases the lock for both.
		var mu sync.Mutex
		arrived := map[int]bool{}
		released := make(chan struct{})
		var once sync.Once
		sleepFor := func(id int) func(int) {
			return func(int) {
				mu.Lock()
				arrived[id] = true
				both := len(arrived) == 2
				mu.Unlock()
				if both {
					once.Do(func() {
						watch.Check()
						if watch.Context().Err() == nil {
							t.Error("the watch did not see the stop request")
						}
						watch.Close(true)
						lock.Release()
						close(released)
					})
				}
				<-released
			}
		}

		type result struct {
			code int
			out  string
			err  error
		}
		results := make([]result, 2)
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				var out strings.Builder
				code, err := StopRun(Options{
					Cwd: f.dir,
					TreeKill: funcKill(func(int) error {
						t.Error("autopilot is never tree-killed")
						return nil
					}),
					IsAlive: func(int) bool { return true },
					Now:     func() time.Time { return fixed },
					Sleep:   sleepFor(i),
					Write:   func(text string) { out.WriteString(text) },
				})
				results[i] = result{code: code, out: out.String(), err: err}
			}(i)
		}
		wg.Wait()
		want := "stopped autopilot (pid " + strconv.Itoa(os.Getpid()) + ")\nresume with: kalfa auto --resume\n"
		for i, r := range results {
			if r.err != nil || r.code != 0 || r.out != want {
				t.Errorf("stop %d: %d %q %v, want 0 %q", i, r.code, r.out, r.err, want)
			}
			mustNotContain(t, r.out, "without recording an interruption")
		}
	})
}

// logEffects records every effect as a line and never touches a process.
func logEffects(log *[]string, signal func(pid int, sig string) (string, error)) KillEffects {
	if signal == nil {
		signal = func(int, string) (string, error) { return SignalSent, nil }
	}
	zero := 0
	return KillEffects{
		Exec: func(command string, args []string) (ExecResult, error) {
			*log = append(*log, strings.TrimSpace("exec "+command+" "+strings.Join(args, " ")))
			return ExecResult{Status: &zero}, nil
		},
		Signal: func(pid int, sig string) (string, error) {
			*log = append(*log, sig+" "+strconv.Itoa(pid))
			return signal(pid, sig)
		},
		Sleep: func(ms int) { *log = append(*log, "wait "+strconv.Itoa(ms)) },
	}
}

func TestTreeKillPlans(t *testing.T) {
	t.Run("Windows uses taskkill /PID <pid> /T /F", func(t *testing.T) {
		want := []KillStep{{Kind: KindExec, Command: "taskkill", Args: []string{"/PID", "4242", "/T", "/F"}}}
		if got := WindowsKillPlan(4242); !reflect.DeepEqual(got, want) {
			t.Errorf("WindowsKillPlan = %+v", got)
		}
		if got := TreeKillPlan(4242, "windows", []int{1, 2, 3}, DefaultGraceMs); !reflect.DeepEqual(got, WindowsKillPlan(4242)) {
			t.Errorf("TreeKillPlan windows = %+v", got)
		}
	})

	t.Run("POSIX sends SIGTERM to each descendant and the root, waits the grace period, then SIGKILL", func(t *testing.T) {
		want := []KillStep{
			{Kind: KindSignal, Pids: []int{103, 102, 101, 100}, Signal: SIGTERM},
			{Kind: KindWait, Ms: 3000},
			{Kind: KindSignal, Pids: []int{103, 102, 101, 100}, Signal: SIGKILL},
		}
		if got := PosixKillPlan(100, []int{101, 102, 103}, 3000); !reflect.DeepEqual(got, want) {
			t.Errorf("PosixKillPlan = %+v", got)
		}
		if got := TreeKillPlan(100, "linux", []int{101}, 10); !reflect.DeepEqual(got, PosixKillPlan(100, []int{101}, 10)) {
			t.Errorf("TreeKillPlan linux = %+v", got)
		}
		if got := TreeKillPlan(100, "darwin", []int{}, 10)[0]; !reflect.DeepEqual(got, KillStep{Kind: KindSignal, Pids: []int{100}, Signal: SIGTERM}) {
			t.Errorf("TreeKillPlan darwin [0] = %+v", got)
		}
	})

	t.Run("finds every descendant from a ps table and ignores unrelated processes", func(t *testing.T) {
		table := ParseProcessTable(strings.Join([]string{
			"    1     0", "  100     1", "  101   100", "  102   101", "  103   100", "  200     1", "  201   200", "garbage", "",
			// Malformed and non-positive rows the parser must drop.
			"    0     1", "   -5     1", "    7", "abc 1",
		}, "\n"))
		found := false
		for _, row := range table {
			if row == [2]int{102, 101} {
				found = true
			}
			if row[0] <= 0 {
				t.Errorf("non-positive pid kept: %v", row)
			}
		}
		if !found || len(table) != 7 {
			t.Errorf("table %v", table)
		}
		got := DescendantsOf(100, table)
		sort.Ints(got)
		if !reflect.DeepEqual(got, []int{101, 102, 103}) {
			t.Errorf("descendants of 100 = %v", got)
		}
		if got := DescendantsOf(999, table); len(got) != 0 {
			t.Errorf("descendants of 999 = %v", got)
		}
	})

	t.Run("executes steps in order through injected effects", func(t *testing.T) {
		var log []string
		effects := logEffects(&log, nil)
		ExecuteKillPlan(PosixKillPlan(10, []int{11}, 50), effects)
		ExecuteKillPlan(WindowsKillPlan(10), effects)
		want := []string{"SIGTERM 11", "SIGTERM 10", "wait 50", "SIGKILL 11", "SIGKILL 10", "exec taskkill /PID 10 /T /F"}
		if !reflect.DeepEqual(log, want) {
			t.Errorf("log %v", log)
		}
	})

	t.Run("systemTreeKill on Windows runs exactly taskkill and never lists processes", func(t *testing.T) {
		var log []string
		listed := 0
		effects := logEffects(&log, nil)
		kill := SystemTreeKill("windows", 50, Inject{Effects: &effects, List: func() (string, error) {
			listed++
			return "", nil
		}})
		if err := kill.Kill(4242); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(log, []string{"exec taskkill /PID 4242 /T /F"}) {
			t.Errorf("log %v", log)
		}
		if listed != 0 {
			t.Errorf("listed %d times", listed)
		}
	})

	t.Run("systemTreeKill on POSIX signals descendants from the process table, waits, then SIGKILLs", func(t *testing.T) {
		var log []string
		effects := logEffects(&log, nil)
		err := SystemTreeKill("linux", 75, Inject{Effects: &effects, List: func() (string, error) {
			return strings.Join([]string{"  100 1", "  101 100", "  102 101", "  300 1"}, "\n"), nil
		}}).Kill(100)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"SIGTERM 102", "SIGTERM 101", "SIGTERM 100", "wait 75", "SIGKILL 102", "SIGKILL 101", "SIGKILL 100"}
		if !reflect.DeepEqual(log, want) {
			t.Errorf("log %v", log)
		}

		log = nil
		err = SystemTreeKill("darwin", 75, Inject{Effects: &effects, List: func() (string, error) {
			return "", errors.New("ps: command not found")
		}}).Kill(100)
		if err == nil || !regexp.MustCompile(`could not list descendants of pid 100.*ps: command not found`).MatchString(err.Error()) {
			t.Errorf("err %v", err)
		}
		// The root is still signalled; the failure is reported, not hidden.
		if !reflect.DeepEqual(log, []string{"SIGTERM 100", "wait 75", "SIGKILL 100"}) {
			t.Errorf("log %v", log)
		}
	})
}

func TestTreeKillFailuresAreSurfaced(t *testing.T) {
	noSleep := func(int) {}
	sent := func(int, string) (string, error) { return SignalSent, nil }

	t.Run("reports a taskkill that exits non-zero, with its stderr", func(t *testing.T) {
		one := 1
		err := SystemTreeKill("windows", 50, Inject{Effects: &KillEffects{
			Exec: func(string, []string) (ExecResult, error) {
				return ExecResult{Status: &one, Stderr: "ERROR: Access is denied.\r\n"}, nil
			},
			Signal: sent,
			Sleep:  noSleep,
		}}).Kill(4242)
		var tke *TreeKillError
		if !errors.As(err, &tke) {
			t.Fatalf("err %v is not a TreeKillError", err)
		}
		mustContain(t, err.Error(), "taskkill /PID 4242 /T /F exited with status 1: ERROR: Access is denied.")
	})

	t.Run("reports a taskkill that could not be spawned", func(t *testing.T) {
		msg := "ENOENT spawnSync taskkill"
		err := SystemTreeKill("windows", 50, Inject{Effects: &KillEffects{
			Exec:   func(string, []string) (ExecResult, error) { return ExecResult{Error: &msg}, nil },
			Signal: sent,
			Sleep:  noSleep,
		}}).Kill(4242)
		if err == nil {
			t.Fatal("no error")
		}
		mustContain(t, err.Error(), "taskkill /PID 4242 /T /F could not run: ENOENT spawnSync taskkill")
	})

	t.Run("reports an exec effect that throws instead of returning", func(t *testing.T) {
		failures := ExecuteKillPlan(WindowsKillPlan(7), KillEffects{
			Exec:   func(string, []string) (ExecResult, error) { return ExecResult{}, errors.New("boom") },
			Signal: sent,
			Sleep:  noSleep,
		})
		if !reflect.DeepEqual(failures, []string{"taskkill /PID 7 /T /F could not run: boom"}) {
			t.Errorf("failures %v", failures)
		}
	})

	t.Run("treats a gone process as fine, keeps signalling the rest after a failure, and reports it", func(t *testing.T) {
		var log []string
		effects := logEffects(&log, func(pid int, _ string) (string, error) {
			if pid == 101 {
				return "", errors.New("kill EPERM")
			}
			if pid == 102 {
				return SignalGone, nil
			}
			return SignalSent, nil
		})
		err := SystemTreeKill("linux", 10, Inject{Effects: &effects, List: func() (string, error) {
			return strings.Join([]string{"100 1", "101 100", "102 101", "103 100"}, "\n"), nil
		}}).Kill(100)
		var tke *TreeKillError
		if !errors.As(err, &tke) {
			t.Fatalf("err %v is not a TreeKillError", err)
		}
		if !reflect.DeepEqual(tke.Failures, []string{"SIGTERM to pid 101 failed: kill EPERM", "SIGKILL to pid 101 failed: kill EPERM"}) {
			t.Errorf("failures %v", tke.Failures)
		}
		// Every other process in the tree was still signalled, both times.
		want := []string{
			"SIGTERM 102", "SIGTERM 103", "SIGTERM 101", "SIGTERM 100", "wait 10",
			"SIGKILL 102", "SIGKILL 103", "SIGKILL 101", "SIGKILL 100",
		}
		if !reflect.DeepEqual(log, want) {
			t.Errorf("log %v", log)
		}
	})

	t.Run("resolves when every signal was sent or found the process already gone", func(t *testing.T) {
		zero := 0
		err := SystemTreeKill("linux", 10, Inject{
			Effects: &KillEffects{
				Exec: func(string, []string) (ExecResult, error) { return ExecResult{Status: &zero}, nil },
				Signal: func(pid int, _ string) (string, error) {
					if pid == 100 {
						return SignalGone, nil
					}
					return SignalSent, nil
				},
				Sleep: noSleep,
			},
			List: func() (string, error) { return "100 1\n101 100", nil },
		}).Kill(100)
		if err != nil {
			t.Errorf("err %v", err)
		}
	})
}
