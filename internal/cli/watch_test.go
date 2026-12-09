package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/state"
)

// This file ports tests/watch.test.ts. An unattended runner that cannot be
// followed is only half a bargain: the operator trades synchronous approval
// for asynchronous review, and then has no way to learn that the run blocked
// an hour ago. These pin the two halves — following a live run, and finding
// out that it ended.
//
// describe('notify') of the same file is ported next to the hook it tests,
// as TestWatchTestNotify in internal/notify, which has the harness that runs
// the test binary as the hook.

// watchRepo is the beforeEach: a temp directory with a state directory.
func watchRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := state.EnsureStateDir(dir, state.StateDir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func watchJournalPath(dir string) string { return filepath.Join(dir, ".kalfa", "journal.jsonl") }

// watchState is state(): the record, over a started run with no tasks.
// fields is the inside of a JSON object, written after the defaults; a key
// given again keeps its place and takes the new value, as a spread does.
func watchState(t *testing.T, dir, fields string) {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal([]byte("{"+fields+"}"), &record); err != nil {
		t.Fatalf("state fields: %v", err)
	}
	text := `{"startedAt":"2026-08-16T15:52:25Z","planPath":"kalfa.plan.json","tasks":{}`
	if fields != "" {
		text += "," + fields
	}
	writeFile(t, statePathOf(dir), text+"}")
}

// appendJournal is journal(): each event, the inside of a JSON object,
// written after the shared timestamp, one line each.
func appendJournal(t *testing.T, dir string, events ...string) {
	t.Helper()
	var b strings.Builder
	for _, e := range events {
		b.WriteString(`{"at":"2026-08-16T15:52:25.000Z",` + e + "}\n")
	}
	appendRaw(t, watchJournalPath(dir), b.String())
}

func appendRaw(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// taskRecord is taskRecord(status).
func taskRecord(status string) string {
	return `{"id":"T","status":"` + status + `","attempts":[],"costUsd":0,"durationMs":0}`
}

func tailTypes(t *testing.T, tail *journalTail) []string {
	t.Helper()
	events, err := tail.read()
	if err != nil {
		t.Fatal(err)
	}
	types := []string{}
	for _, e := range events {
		typ, _ := e.field("type")
		s, _ := typ.(string)
		types = append(types, s)
	}
	return types
}

func TestJournalTail(t *testing.T) {
	t.Run("returns only what was appended since the last read", func(t *testing.T) {
		dir := watchRepo(t)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`)
		tail := newJournalTail(watchJournalPath(dir))

		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"run_start"}) {
			t.Fatalf("first read = %v", got)
		}
		if got := tailTypes(t, tail); len(got) != 0 {
			t.Fatalf("second read = %v, want nothing", got)
		}
		appendJournal(t, dir, `"runId":"r1","type":"task_start","taskId":"T1"`)
		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"task_start"}) {
			t.Fatalf("third read = %v", got)
		}
	})

	t.Run("holds back a half-written line rather than losing the event", func(t *testing.T) {
		dir := watchRepo(t)
		path := watchJournalPath(dir)
		tail := newJournalTail(path)
		appendRaw(t, path, `{"runId":"r1","type":"task_st`)
		if got := tailTypes(t, tail); len(got) != 0 {
			t.Fatalf("read = %v, want nothing", got)
		}
		appendRaw(t, path, "art\",\"at\":\"now\"}\n")
		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"task_start"}) {
			t.Fatalf("read = %v", got)
		}
	})

	t.Run("re-reads from the start when the file shrinks under it", func(t *testing.T) {
		dir := watchRepo(t)
		path := watchJournalPath(dir)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`)
		tail := newJournalTail(path)
		tailTypes(t, tail)

		writeFile(t, path, `{"at":"now","runId":"r1","type":"run_end"}`+"\n")
		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"run_end"}) {
			t.Fatalf("read = %v", got)
		}
	})

	t.Run("is empty, not broken, before the run has written anything", func(t *testing.T) {
		dir := watchRepo(t)
		events, err := newJournalTail(filepath.Join(dir, ".kalfa", "nothing.jsonl")).read()
		if err != nil || len(events) != 0 {
			t.Fatalf("read = %v, %v", events, err)
		}
	})

	// Not in watch.test.ts: the checkpoint of ADR 0094, a line cut inside a
	// multibyte character, and what readDetailed reports.
	t.Run("re-reads from the start when the file is rewritten in place to a larger size", func(t *testing.T) {
		dir := watchRepo(t)
		path := watchJournalPath(dir)
		writeFile(t, path, `{"type":"a"}`+"\n")
		tail := newJournalTail(path)
		tailTypes(t, tail)
		writeFile(t, path, `{"type":"b"}`+"\n"+`{"type":"c"}`+"\n")
		out, err := tail.readDetailed()
		if err != nil {
			t.Fatal(err)
		}
		if !out.Reset || len(out.Entries) != 2 {
			t.Fatalf("readDetailed = %+v, want a reset with b and c", out)
		}
	})

	t.Run("keeps only the last JOURNAL_CHECKPOINT_BYTES consumed as its checkpoint", func(t *testing.T) {
		dir := watchRepo(t)
		path := watchJournalPath(dir)
		line := `{"type":"x","pad":"` + strings.Repeat("p", 300) + `"}` + "\n"
		writeFile(t, path, line)
		tail := newJournalTail(path)
		tailTypes(t, tail)
		if len(tail.checkpoint) != journalCheckpointBytes || string(tail.checkpoint) != line[len(line)-256:] {
			t.Fatalf("checkpoint has %d bytes", len(tail.checkpoint))
		}
		appendRaw(t, path, `{"type":"y"}`+"\n")
		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"y"}) {
			t.Fatalf("read = %v", got)
		}
	})

	t.Run("holds a multibyte character split across reads as bytes", func(t *testing.T) {
		dir := watchRepo(t)
		path := watchJournalPath(dir)
		full := []byte(`{"type":"ş"}` + "\n")
		cut := strings.Index(string(full), "ş") + 1
		appendRaw(t, path, string(full[:cut]))
		tail := newJournalTail(path)
		tailTypes(t, tail)
		appendRaw(t, path, string(full[cut:]))
		if got := tailTypes(t, tail); !reflect.DeepEqual(got, []string{"ş"}) {
			t.Fatalf("read = %q", got)
		}
	})

	t.Run("counts complete lines that are not JSON and skips blank ones", func(t *testing.T) {
		dir := watchRepo(t)
		path := watchJournalPath(dir)
		writeFile(t, path, "nope\n  \n{\"type\":\"a\"}\n{bad\n")
		out, err := newJournalTail(path).readDetailed()
		if err != nil {
			t.Fatal(err)
		}
		if out.Malformed != 2 || len(out.Entries) != 1 || out.Reset {
			t.Fatalf("readDetailed = %+v", out)
		}
	})
}

// describe('event descriptions'). journal.Describe is the port of
// describe(); internal/journal tests it in full.
func TestWatchEventDescriptions(t *testing.T) {
	describe := func(text string) (string, bool) {
		var event map[string]any
		if err := json.Unmarshal([]byte(text), &event); err != nil {
			t.Fatal(err)
		}
		return journal.Describe(event)
	}

	t.Run("names the active phase in the operator's words", func(t *testing.T) {
		line, _ := describe(`{"at":"now","runId":"r1","type":"phase","taskId":"T5","attempt":2,"phase":"builder"}`)
		mustContain(t, line, "builder running")
	})

	t.Run("prints the command a gate is about to run", func(t *testing.T) {
		line, _ := describe(`{"at":"now","runId":"r1","type":"command_started","taskId":"T5","attempt":2,` +
			`"name":"test","command":"godot --headless --run-tests"}`)
		mustContain(t, line, "godot --headless --run-tests")
	})

	t.Run("renders a queue's start, goal phases and end", func(t *testing.T) {
		for _, c := range []struct{ event, want string }{
			{`{"at":"now","runId":"q1","type":"queue_start","queueId":"q1","goals":3}`, "queue q1 started · 3 pending goal(s)"},
			{`{"at":"now","runId":"q1","type":"queue_goal","queueId":"q1","goalId":"G2","phase":"running"}`, "queue q1 · goal G2 · running"},
			{`{"at":"now","runId":"q1","type":"queue_goal","queueId":"q1","goalId":"G3","phase":"failed","reason":"the plan did not validate"}`,
				"queue q1 · goal G3 · failed — the plan did not validate"},
			{`{"at":"now","runId":"q1","type":"queue_end","queueId":"q1","reason":"no_pending","done":2,"failed":1,"costUsd":1.5,"finalBranch":"kalfa/20261207-120000"}`,
				"queue q1 ended · no_pending · 2 done, 1 failed · kalfa/20261207-120000"},
		} {
			if got, ok := describe(c.event); !ok || got != c.want {
				t.Errorf("describe(%s) = %q, %v; want %q", c.event, got, ok, c.want)
			}
		}
	})

	t.Run("says nothing for events that add nothing", func(t *testing.T) {
		if line, ok := describe(`{"at":"now","runId":"r1","type":"artifact_failed"}`); ok {
			t.Fatalf("describe = %q, want undefined", line)
		}
	})
}

// captureWatch is capture(): watchRun with every write collected and sleep
// a no-op.
func captureWatch(t *testing.T, dir string, asJSON bool) (int, string) {
	t.Helper()
	var out strings.Builder
	code, err := watchRun(watchOptions{
		Cwd: dir, JSON: asJSON,
		Write: func(text string) { out.WriteString(text) },
		Sleep: func(context.Context, int) {},
	})
	if err != nil {
		t.Fatalf("watchRun: %v", err)
	}
	return code, out.String()
}

func TestWatchRun(t *testing.T) {
	t.Run("exits 1 with nothing to watch", func(t *testing.T) {
		code, out := captureWatch(t, watchRepo(t), false)
		if code != watchExit.NothingToWatch {
			t.Errorf("code = %d", code)
		}
		mustContain(t, out, "no run state found")
	})

	t.Run("exits 0 when a finished run left everything done", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z","tasks":{"T1":`+taskRecord("done")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`, `"runId":"r1","type":"run_end"`)

		code, out := captureWatch(t, dir, false)
		if code != watchExit.Clean {
			t.Errorf("code = %d\n%s", code, out)
		}
		mustContain(t, out, "finished")
	})

	t.Run("exits 2 when the run finished but something needs a human", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z",`+
			`"tasks":{"T1":`+taskRecord("done")+`,"T2":`+taskRecord("blocked")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_end"`)

		code, out := captureWatch(t, dir, false)
		if code != watchExit.NeedsYou {
			t.Errorf("code = %d\n%s", code, out)
		}
		mustContain(t, out, "read BLOCKED.md")
	})

	t.Run("does not take a resumed run for finished because an earlier run_end is in the journal", func(t *testing.T) {
		// Finished once, then resumed under the same id: the resume cleared
		// finishedAt and wrote a new run_start. If it then died, that is what
		// the watcher must say, not that the run finished.
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","tasks":{"T1":`+taskRecord("running")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`, `"runId":"r1","type":"run_end"`, `"runId":"r1","type":"run_start"`)

		if code, out := captureWatch(t, dir, false); code != watchExit.Died {
			t.Errorf("code = %d\n%s", code, out)
		}
	})

	t.Run("exits 3 rather than waiting forever for a run that died", func(t *testing.T) {
		// No lock, no finishedAt, no run_end: the process was killed or the
		// machine rebooted.
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","tasks":{"T1":`+taskRecord("running")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`)

		code, out := captureWatch(t, dir, false)
		if code != watchExit.Died {
			t.Errorf("code = %d", code)
		}
		mustContain(t, out, "kalfa run --run-id r1")
	})

	// The TypeScript runs the watcher as its own process for 2.5s, because
	// an unref'd poll timer let node exit with the run still going and only
	// a real process shows that. The Go analogue of that bug is a default
	// sleep that does not wait: this runs watchRun with the real sleep, a
	// lock held by this process and the real pid check, and finishes the run
	// only after several polls.
	t.Run("does not exit while the run it is watching is still alive", func(t *testing.T) {
		dir := watchRepo(t)
		writeFile(t, lockPathOf(dir), `{"pid":`+strconv.Itoa(os.Getpid())+`,"runId":"r1","startedAt":"2026-08-16T15:52:25Z"}`)
		watchState(t, dir, `"runId":"r1","tasks":{"T1":`+taskRecord("running")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`)

		const polls = 5
		checks := 0
		finishedAfter := 0
		started := time.Now()
		code, err := watchRun(watchOptions{
			Cwd: dir, PollMs: 5,
			Write: func(string) {},
			IsAlive: func(pid int) bool {
				checks++
				alive := state.IsProcessAlive(pid)
				if !alive {
					t.Errorf("the real check says this process (%d) is not alive", pid)
				}
				if checks == polls {
					// And it still ends when the run does.
					finishedAfter = checks
					watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z","tasks":{"T1":`+taskRecord("done")+`}`)
					appendJournal(t, dir, `"runId":"r1","type":"run_end"`)
				}
				return alive
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if code != watchExit.Clean || finishedAfter != polls || checks != polls {
			t.Fatalf("code = %d after %d checks, want clean after %d", code, checks, polls)
		}
		// polls-1 real sleeps of 5ms each came between the checks.
		if elapsed := time.Since(started); elapsed < (polls-1)*5*time.Millisecond {
			t.Fatalf("the watcher took %v, so it did not sleep between polls", elapsed)
		}
	})

	t.Run("catches up on a run already in progress before following it", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z","tasks":{"T1":`+taskRecord("done")+`}`)
		appendJournal(t, dir,
			`"runId":"r1","type":"run_start","total":3`,
			`"runId":"r1","type":"task_start","taskId":"T1","title":"First"`,
			`"runId":"r1","type":"task_done","taskId":"T1","commit":"abcdef1234"`,
			`"runId":"r1","type":"run_end"`,
		)

		_, out := captureWatch(t, dir, false)
		mustContain(t, out, "watching run r1")
		mustContain(t, out, "4 events so far")
		mustContain(t, out, "T1 DONE")
	})

	t.Run("ignores events belonging to a different run", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r2","finishedAt":"2026-08-16T18:00:00Z","tasks":{}`)
		appendJournal(t, dir, `"runId":"r1","type":"task_blocked","taskId":"T9","reason":"old run"`)
		appendJournal(t, dir, `"runId":"r2","type":"run_end"`)

		_, out := captureWatch(t, dir, false)
		mustNotContain(t, out, "T9")
	})

	t.Run("emits raw events under --json, for a consumer that is not a person", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z","tasks":{}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`, `"runId":"r1","type":"run_end"`)

		_, out := captureWatch(t, dir, true)
		var types []any
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(l), &parsed); err != nil {
				t.Fatalf("line %q: %v", l, err)
			}
			types = append(types, parsed["type"])
		}
		if !reflect.DeepEqual(types, []any{"run_start", "run_end"}) {
			t.Fatalf("types = %v", types)
		}
	})
}

// Not in watch.test.ts: the exact text of the transitions, the JSON
// re-serialisation, the autopilot exits and the errors where the TypeScript
// throws.
func TestWatchRunOutput(t *testing.T) {
	t.Run("writes the backlog, the live transitions and the report", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","branch":"kalfa/x","parallel":2,`+
			`"tasks":{"T1":`+taskRecord("running")+`,"T2":`+taskRecord("blocked")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start","total":2,"branch":"kalfa/x"`)
		ticks := 0
		var out strings.Builder
		code, err := watchRun(watchOptions{
			Cwd: dir, Write: func(s string) { out.WriteString(s) },
			IsAlive: func(int) bool { return true },
			Sleep: func(context.Context, int) {
				ticks++
				writeFile(t, lockPathOf(dir), `{"pid":1,"runId":"r1","startedAt":"x"}`)
				if ticks == 1 {
					appendRaw(t, watchJournalPath(dir), `{"at":"2026-08-16T15:53:07.000Z","runId":"r1","type":"task_blocked","taskId":"T2","attempt":1,"reason":"no"}`+"\n")
				} else {
					appendRaw(t, watchJournalPath(dir), `{"at":"2026-08-16T15:54:00.000Z","runId":"r1","type":"run_end"}`+"\n")
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := "watching run r1 on kalfa/x\n" +
			"up to 2 tasks at once — running now: T\n" +
			"1 events so far, 0/2 tasks done\n" +
			"  run started — 2 tasks on kalfa/x\n" +
			"\n" +
			"\nrun r1 is no longer running and never finished.\nresume it with: kalfa run --run-id r1\n"
		// No lock on the first tick: the run is gone before any sleep.
		if code != watchExit.Died || out.String() != want {
			t.Fatalf("code = %d, out:\n%q\nwant:\n%q", code, out.String(), want)
		}

		writeFile(t, lockPathOf(dir), `{"pid":1,"runId":"r1","startedAt":"x"}`)
		out.Reset()
		ticks = 0
		code, err = watchRun(watchOptions{
			Cwd: dir, Write: func(s string) { out.WriteString(s) },
			IsAlive: func(int) bool { return true },
			Sleep: func(context.Context, int) {
				ticks++
				if ticks == 1 {
					appendRaw(t, watchJournalPath(dir), `{"at":"2026-08-16T15:53:07.000Z","runId":"r1","type":"task_blocked","taskId":"T2","attempt":1,"reason":"no"}`+"\n")
				} else {
					appendRaw(t, watchJournalPath(dir), `{"at":"2026-08-16T15:54:00.000Z","runId":"r1","type":"run_end"}`+"\n")
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		want = "watching run r1 on kalfa/x\n" +
			"up to 2 tasks at once — running now: T\n" +
			"1 events so far, 0/2 tasks done\n" +
			"  run started — 2 tasks on kalfa/x\n" +
			"\n" +
			"15:53:07  T2/1 BLOCKED — no\n" +
			"15:54:00  run finished\n" +
			"\nrun r1 finished — 0 done, 1 blocked, 0 skipped  ·  $0.0000\n" +
			"read BLOCKED.md for what needs you\n" +
			"1 task(s) were interrupted mid-task — resume with: kalfa run --run-id r1\n"
		if code != watchExit.NeedsYou || out.String() != want {
			t.Fatalf("code = %d, out:\n%q\nwant:\n%q", code, out.String(), want)
		}
	})

	t.Run("writes each event as JSON.stringify of the parsed line", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z","tasks":{}`)
		appendRaw(t, watchJournalPath(dir), `{ "runId": "r1", "type": "run_end", "b": 1.50, "2": "é", "a": 1e400 }`+"\n")
		_, out := captureWatch(t, dir, true)
		if want := `{"2":"é","runId":"r1","type":"run_end","b":1.5,"a":null}` + "\n"; out != want {
			t.Fatalf("out = %q, want %q", out, want)
		}
	})

	t.Run("follows an autopilot chain to its end", func(t *testing.T) {
		const id = "20260816-155225"
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"`+id+`","tasks":{}`)
		if err := state.SaveChain(dir, state.ChainState{
			ChainID: id, StartedAt: "2026-08-16T15:52:25.000Z", PlanPath: "kalfa.plan.json", Phase: "run",
			Runs: []state.AutoRound{{RunID: id, Status: "running"}},
		}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, lockPathOf(dir), `{"pid":7,"runId":"`+id+`","startedAt":"x","command":"kalfa auto"}`)
		appendJournal(t, dir, `"runId":"`+id+`","type":"auto_start","chainId":"`+id+`"`)
		var out strings.Builder
		ticks := 0
		code, err := watchRun(watchOptions{
			Cwd: dir, Write: func(s string) { out.WriteString(s) },
			IsAlive: func(int) bool { return true },
			Sleep: func(context.Context, int) {
				if ticks++; ticks > 1 {
					t.Fatalf("still watching after %d ticks:\n%s", ticks, out.String())
				}
				// A later round's run, then the chain's end.
				appendRaw(t, watchJournalPath(dir),
					`{"at":"2026-08-16T15:59:00.000Z","runId":"r2","type":"auto_round","chainId":"`+id+`","round":1,"branch":"b2"}`+"\n"+
						`{"at":"2026-08-16T15:59:30.000Z","runId":"r2","type":"task_done","taskId":"T1"}`+"\n"+
						`{"at":"2026-08-16T16:00:00.000Z","runId":"r2","type":"auto_end","chainId":"`+id+`","reason":"followup_failed"}`+"\n")
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := "watching run " + id + "\n1 events so far, 0/? tasks done\n  autopilot " + id + " started\n\n" +
			"15:59:00  autopilot " + id + " round 1 · run r2 on b2\n" +
			"15:59:30  T1 DONE\n" +
			"16:00:00  autopilot " + id + " ended · followup_failed\n"
		if code != watchExit.NeedsYou || out.String() != want {
			t.Fatalf("code = %d, out:\n%q\nwant:\n%q", code, out.String(), want)
		}

		// The lock gone and no auto_end: the chain died.
		if err := os.Remove(lockPathOf(dir)); err != nil {
			t.Fatal(err)
		}
		writeFile(t, watchJournalPath(dir), "")
		out.Reset()
		code, err = watchRun(watchOptions{Cwd: dir, Write: func(s string) { out.WriteString(s) }, Sleep: func(context.Context, int) {}})
		if err != nil || code != watchExit.Died {
			t.Fatalf("code = %d, err = %v", code, err)
		}
		mustContain(t, out.String(), "autopilot "+id+" is no longer running. Resume with: kalfa auto --resume\n")
	})

	t.Run("follows the queue whose goal ran the watched chain", func(t *testing.T) {
		const id = "20260816-155225"
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"`+id+`","tasks":{}`)
		if err := state.SaveChain(dir, state.ChainState{
			ChainID: id, StartedAt: "2026-08-16T15:52:25.000Z", PlanPath: "kalfa.plan.json", Phase: "run",
			Runs: []state.AutoRound{{RunID: id, Status: "running"}},
		}); err != nil {
			t.Fatal(err)
		}
		fabricateQueue(t, dir, func(q *state.QueueState) {
			q.QueueID = "20260816-150000"
			q.Goals[1].ChainID = strPtr(id)
		})
		writeFile(t, lockPathOf(dir), `{"pid":7,"runId":"`+id+`","startedAt":"x","command":"kalfa auto"}`)
		appendJournal(t, dir,
			// Older than the last five, so only a queue_ prefix shows it.
			`"runId":"20260816-150000","type":"queue_goal","queueId":"20260816-150000","goalId":"G2","phase":"running"`,
			`"runId":"other","type":"queue_goal","queueId":"other","goalId":"G9","phase":"running"`,
		)
		for i := 0; i < 5; i++ {
			appendJournal(t, dir, `"runId":"`+id+`","type":"artifact_failed"`)
		}
		appendJournal(t, dir, `"runId":"`+id+`","type":"auto_end","chainId":"`+id+`","reason":"converged"`)
		var out strings.Builder
		code, err := watchRun(watchOptions{
			Cwd: dir, Write: func(s string) { out.WriteString(s) },
			IsAlive: func(int) bool { return true },
			Sleep:   func(context.Context, int) { t.Fatal("slept after auto_end") },
		})
		if err != nil || code != watchExit.Clean {
			t.Fatalf("code = %d, err = %v\n%s", code, err, out.String())
		}
		want := "watching run " + id + "\n7 events so far, 0/? tasks done\n" +
			"  queue 20260816-150000 · goal G2 · running\n" +
			"  autopilot " + id + " ended · converged\n\n"
		if out.String() != want {
			t.Fatalf("out:\n%q\nwant:\n%q", out.String(), want)
		}
	})

	t.Run("fails as the TypeScript throws on a matched event with no at", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","tasks":{}`)
		writeFile(t, lockPathOf(dir), `{"pid":1,"runId":"r1","startedAt":"x"}`)
		_, err := watchRun(watchOptions{
			Cwd: dir, Write: func(string) {}, IsAlive: func(int) bool { return true },
			Sleep: func(context.Context, int) {
				appendRaw(t, watchJournalPath(dir), `{"runId":"r1","type":"run_end"}`+"\n")
			},
		})
		if err == nil || err.Error() != "Cannot read properties of undefined (reading 'slice')" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("fails with describe's TypeError", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","finishedAt":"x","tasks":{}`)
		appendJournal(t, dir, `"runId":"r1","type":"gates_done","results":5`)
		_, err := watchRun(watchOptions{Cwd: dir, Write: func(string) {}, Sleep: func(context.Context, int) {}})
		if err == nil || err.Error() != "results.filter is not a function" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("ends with nothingToWatch once its context is done", func(t *testing.T) {
		dir := watchRepo(t)
		watchState(t, dir, `"runId":"r1","tasks":{}`)
		writeFile(t, lockPathOf(dir), `{"pid":1,"runId":"r1","startedAt":"x"}`)
		ctx, cancel := context.WithCancel(context.Background())
		var out strings.Builder
		code, err := watchRun(watchOptions{
			Cwd: dir, Ctx: ctx, Write: func(s string) { out.WriteString(s) },
			IsAlive: func(int) bool { return true },
			Sleep:   func(context.Context, int) { cancel() },
		})
		if err != nil || code != watchExit.NothingToWatch {
			t.Fatalf("code = %d, err = %v", code, err)
		}
		if want := "watching run r1\n\n"; out.String() != want {
			t.Fatalf("out = %q, want %q", out.String(), want)
		}
	})
}

// syncBuffer is a writer the watch goroutine and the test share.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The --watch branch of `kalfa status`, through cli.Run.
func TestStatusWatchCommand(t *testing.T) {
	t.Run("ends on an interrupt through the env signal seam with exit 1", func(t *testing.T) {
		dir := watchRepo(t)
		writeFile(t, lockPathOf(dir), `{"pid":`+strconv.Itoa(os.Getpid())+`,"runId":"r1","startedAt":"2026-08-16T15:52:25Z"}`)
		watchState(t, dir, `"runId":"r1","tasks":{"T1":`+taskRecord("running")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_start"`)

		registered := make(chan chan<- os.Signal, 1)
		var stopped sync.WaitGroup
		stopped.Add(1)
		var once sync.Once
		stdout, stderr := &syncBuffer{}, &syncBuffer{}
		done := make(chan int, 1)
		go func() {
			done <- Run(context.Background(), []string{"status", "--watch", "--interval", "100"}, Env{
				Cwd: dir, Stdout: stdout, Stderr: stderr,
				NotifySignals: func(c chan<- os.Signal) func() {
					registered <- c
					return func() { once.Do(stopped.Done) }
				},
			})
		}()
		c := <-registered
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(stdout.String(), "watching run r1") {
			if time.Now().After(deadline) {
				t.Fatalf("the watcher never caught up: %q", stdout.String())
			}
			time.Sleep(time.Millisecond)
		}
		select {
		case code := <-done:
			t.Fatalf("the watcher exited %d with the run still going", code)
		case <-time.After(20 * time.Millisecond):
		}
		c <- os.Interrupt
		select {
		case code := <-done:
			if code != watchExit.NothingToWatch {
				t.Errorf("code = %d, want 1", code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the interrupt did not end the watch")
		}
		stopped.Wait()
		if want := "watching run r1\n1 events so far, 0/1 tasks done\n  run started — ? tasks\n\n"; stdout.String() != want || stderr.String() != "" {
			t.Errorf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
		}
	})

	run := func(t *testing.T, dir string, args ...string) (string, string, int) {
		t.Helper()
		var out, errOut strings.Builder
		code := Run(context.Background(), append([]string{"status"}, args...),
			Env{Cwd: dir, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
		return out.String(), errOut.String(), code
	}

	t.Run("writes everything to stdout and exits with watchRun's code", func(t *testing.T) {
		dir := watchRepo(t)
		out, errOut, code := run(t, dir, "--watch")
		if code != watchExit.NothingToWatch || errOut != "" ||
			out != "kalfa: no run state found — nothing has been run in this repository yet\n" {
			t.Errorf("got %q %q %d", out, errOut, code)
		}

		watchState(t, dir, `"runId":"r1","finishedAt":"2026-08-16T18:00:00Z","tasks":{"T1":`+taskRecord("blocked")+`}`)
		appendJournal(t, dir, `"runId":"r1","type":"run_end"`)
		writeFile(t, filepath.Join(dir, "kalfa.plan.json"), `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"One"}]}`)
		out, errOut, code = run(t, dir, "--watch", "--interval", "abc")
		if code != watchExit.NeedsYou || errOut != "" {
			t.Errorf("got %q %q %d", out, errOut, code)
		}
		// The plan loaded, so the board is drawn before the summary.
		mustContain(t, out, "T1")
		mustContain(t, out, "One")
		mustContain(t, out, "\nrun r1 finished — 0 done, 1 blocked, 0 skipped")

		out, _, code = run(t, dir, "--watch", "--json")
		if code != watchExit.NeedsYou || out != `{"at":"2026-08-16T15:52:25.000Z","runId":"r1","type":"run_end"}`+"\n" {
			t.Errorf("got %q %d", out, code)
		}
	})

	t.Run("reads --interval as Math.max(100, Number(ms) || 1000)", func(t *testing.T) {
		for in, want := range map[string]int{
			"1000": 1000, "abc": 1000, "0": 1000, "": 1000, "50": 100, "250": 250, " 0x10 ": 100,
			"150.9": 150, "-5": 100, "1e10": 1, "Infinity": 1,
		} {
			if got := watchPollMs(in); got != want {
				t.Errorf("watchPollMs(%q) = %d, want %d", in, got, want)
			}
		}
	})
}
