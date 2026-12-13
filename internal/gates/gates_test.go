package gates

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// No test here runs in parallel: process.TaskkillCommand and the helper
// environment variable are process-wide.

func boolp(b bool) *bool { return &b }

func TestTrimOutput(t *testing.T) {
	t.Run("keeps short output untouched", func(t *testing.T) {
		if got := TrimOutput("  hello  ", 100); got != "hello" {
			t.Errorf("TrimOutput = %q, want %q", got, "hello")
		}
	})

	t.Run("keeps the tail, where compilers put the errors", func(t *testing.T) {
		text := strings.Repeat("a", 200) + "THE ERROR"
		trimmed := TrimOutput(text, 20)
		if !strings.Contains(trimmed, "THE ERROR") {
			t.Errorf("%q does not contain THE ERROR", trimmed)
		}
		if !strings.Contains(trimmed, "characters trimmed") {
			t.Errorf("%q does not contain the trimmed marker", trimmed)
		}
		if strings.HasPrefix(trimmed, strings.Repeat("a", 20)) {
			t.Errorf("%q starts with the head", trimmed)
		}
		// The exact marker text of gates.ts.
		want := "[... 189 characters trimmed ...]\n" + strings.Repeat("a", 11) + "THE ERROR"
		if trimmed != want {
			t.Errorf("TrimOutput = %q, want %q", trimmed, want)
		}
	})

	t.Run("counts UTF-16 code units", func(t *testing.T) {
		// Each emoji is two UTF-16 units: the tail of 4 units is two of them.
		got := TrimOutput("\U0001F600\U0001F601\U0001F602", 4)
		want := "[... 2 characters trimmed ...]\n\U0001F601\U0001F602"
		if got != want {
			t.Errorf("TrimOutput = %q, want %q", got, want)
		}
	})
}

func TestRunGates(t *testing.T) {
	t.Run("runs gates in order and reports success", func(t *testing.T) {
		results := RunGates(context.Background(), []config.Gate{
			gate(func(g *config.Gate) { g.Name, g.Run = "first", "echo one" }),
			gate(func(g *config.Gate) { g.Name, g.Run = "second", "echo two" }),
		}, cwd(t), nil)
		if len(results) != 2 || results[0].Name != "first" || !results[0].Ok || results[1].Name != "second" || !results[1].Ok {
			t.Fatalf("results = %+v", results)
		}
		if !strings.Contains(results[0].Output, "one") {
			t.Errorf("output %q does not contain one", results[0].Output)
		}
	})

	t.Run("skips later gates after a required failure, to avoid cascade noise", func(t *testing.T) {
		results := RunGates(context.Background(), []config.Gate{
			gate(func(g *config.Gate) { g.Name, g.Run = "typecheck", "exit 3" }),
			gate(func(g *config.Gate) { g.Name, g.Run = "test", "echo should-not-run" }),
		}, cwd(t), nil)
		if len(results) != 2 {
			t.Fatalf("results = %+v", results)
		}
		if results[0].Ok {
			t.Error("results[0].Ok = true")
		}
		if results[0].ExitCode != 3 {
			t.Errorf("results[0].ExitCode = %d, want 3", results[0].ExitCode)
		}
		if results[1].Skipped == nil || !*results[1].Skipped {
			t.Error("results[1] not skipped")
		}
		if results[1].Output != "" {
			t.Errorf("results[1].Output = %q", results[1].Output)
		}
		// The whole skipped shape of gates.ts:205-213.
		command := "echo should-not-run"
		want := types.GateResult{Name: "test", Ok: false, ExitCode: -1, Output: "", DurationMs: 0, Skipped: boolp(true), Command: &command}
		if !reflect.DeepEqual(results[1], want) {
			t.Errorf("results[1] = %+v, want %+v", results[1], want)
		}
	})

	t.Run("continues past a non-required failure", func(t *testing.T) {
		results := RunGates(context.Background(), []config.Gate{
			gate(func(g *config.Gate) { g.Name, g.Run, g.Required = "lint", "exit 1", false }),
			gate(func(g *config.Gate) { g.Name, g.Run = "test", "echo ran" }),
		}, cwd(t), nil)
		if results[1].Skipped != nil {
			t.Errorf("results[1].Skipped = %v, want unset", *results[1].Skipped)
		}
		if !results[1].Ok {
			t.Error("results[1].Ok = false")
		}
	})

	t.Run("captures stderr, since that is where failures usually speak", func(t *testing.T) {
		results := RunGates(context.Background(), []config.Gate{
			gate(func(g *config.Gate) { g.Run = "echo boom 1>&2; exit 1" }),
		}, cwd(t), nil)
		if !strings.Contains(results[0].Output, "boom") {
			t.Errorf("output %q does not contain boom", results[0].Output)
		}
	})
}

func TestRunGateTreeKillLeavingAZombieDescendant(t *testing.T) {
	t.Run("counts the killed, unreaped descendant as dead in the death assertion", func(t *testing.T) {
		runZombieCase(t)
	})
}

// SPEC R1. The gate runs under a shell, and `&& echo after` keeps the shell
// from exec'ing the helper in its place on POSIX, so the helper is a
// grandchild holding the pipes. It prints its own pid so the test can check
// it died, and clean it up if it did not.
func TestRunGateKillsTheWholeTree(t *testing.T) {
	hang := bin() + " && echo after"

	t.Run("returns soon after timeout_ms even though a grandchild holds the pipes", func(t *testing.T) {
		t.Setenv(helperEnv, "hang")
		started := time.Now()
		result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "hang", hang, 500 }), cwd(t), nil)
		elapsed := time.Since(started)
		pid, found := pidIn(result.Output)
		defer killPid(pid)
		if result.Ok {
			t.Error("ok = true")
		}
		if !strings.Contains(result.Output, `Gate "hang" timed out after 500ms.`) {
			t.Errorf("output = %q", result.Output)
		}
		if elapsed >= 10*time.Second {
			t.Errorf("elapsed = %v, want < 10s", elapsed)
		}
		// Under a loaded runner the helper may not have printed its pid in
		// 500ms; the bound above is the regression, the death check a bonus.
		if found && !settleDeath(pid) {
			t.Errorf("grandchild %d still alive", pid)
		}
	})

	t.Run("returns soon after an abort, the same way", func(t *testing.T) {
		t.Setenv(helperEnv, "hang")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := time.Now()
		// Abort once the helper has started and printed its pid, so the kill
		// always has a grandchild to reach.
		seen := ""
		result := RunGate(ctx, gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "hang", hang, 60_000 }), cwd(t), &GateObserver{
			OnOutput: func(_ config.Gate, _, chunk string) {
				seen += chunk
				if _, ok := pidIn(seen); ok {
					cancel()
				}
			},
		})
		elapsed := time.Since(started)
		pid, found := pidIn(result.Output)
		defer killPid(pid)
		if result.Ok {
			t.Error("ok = true")
		}
		if elapsed >= 10*time.Second {
			t.Errorf("elapsed = %v, want < 10s", elapsed)
		}
		if !found {
			t.Fatalf("no pid in output %q", result.Output)
		}
		if !settleDeath(pid) {
			t.Errorf("grandchild %d still alive", pid)
		}
	})
}

func TestBlockingFailures(t *testing.T) {
	t.Run("ignores failures from non-required gates", func(t *testing.T) {
		gates := []config.Gate{
			gate(func(g *config.Gate) { g.Name, g.Required = "lint", false }),
			gate(func(g *config.Gate) { g.Name = "test" }),
		}
		failures := BlockingFailures([]types.GateResult{
			{Name: "lint", Ok: false, ExitCode: 1, Output: "x", DurationMs: 1},
			{Name: "test", Ok: false, ExitCode: 1, Output: "y", DurationMs: 1},
		}, gates)
		if len(failures) != 1 || failures[0].Name != "test" {
			t.Errorf("failures = %+v, want [test]", failures)
		}
	})

	t.Run("ignores gates that never ran", func(t *testing.T) {
		gates := []config.Gate{gate(func(g *config.Gate) { g.Name = "test" })}
		failures := BlockingFailures([]types.GateResult{
			{Name: "test", Ok: false, ExitCode: -1, Output: "", DurationMs: 0, Skipped: boolp(true)},
		}, gates)
		if len(failures) != 0 {
			t.Errorf("failures = %+v, want none", failures)
		}
	})
}

func TestGatesForTask(t *testing.T) {
	named := func(names ...string) []config.Gate {
		var out []config.Gate
		for _, n := range names {
			out = append(out, gate(func(g *config.Gate) { g.Name = n }))
		}
		return out
	}

	t.Run("returns all gates when the task names none", func(t *testing.T) {
		if got := GatesForTask(named("a", "b"), nil); len(got) != 2 {
			t.Errorf("len = %d, want 2", len(got))
		}
	})

	t.Run("selects named gates in config order, not the order named", func(t *testing.T) {
		got := GatesForTask(named("a", "b", "c"), []string{"c", "a"})
		var names []string
		for _, g := range got {
			names = append(names, g.Name)
		}
		if !reflect.DeepEqual(names, []string{"a", "c"}) {
			t.Errorf("names = %v, want [a c]", names)
		}
	})
}

// SPEC R4. The gate writes the bytes of a multi-byte character in two writes
// with a pause between, so they arrive as two chunks; decoding each chunk on
// its own turned both halves into U+FFFD.
func TestRunGateMultiByteSplit(t *testing.T) {
	t.Run("arrives intact in the output and onOutput", func(t *testing.T) {
		t.Setenv(helperEnv, "split")
		dir := tempDir(t, "kalfa-gate-utf8-")
		var chunks []string
		result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Name, g.Run = "utf8", bin() }), dir, &GateObserver{
			OnOutput: func(_ config.Gate, _, chunk string) { chunks = append(chunks, chunk) },
		})
		seen := strings.Join(chunks, "")
		if !result.Ok {
			t.Errorf("ok = false: %q", result.Output)
		}
		if result.Output != "a€z" {
			t.Errorf("output = %q, want %q", result.Output, "a€z")
		}
		if seen != "a€z" {
			t.Errorf("seen = %q, want %q", seen, "a€z")
		}
		if strings.Contains(result.Output, replacementCh) {
			t.Errorf("output %q holds U+FFFD", result.Output)
		}
	})
}

// Review finding 20261203-124337:R1:1. On Windows the gate's timeout kills
// through taskkill; when that cannot start or exits nonzero, the shell used
// to stay alive and the gate never settled. process.TaskkillCommand stands
// in for the PATH the TypeScript test empties.
func TestRunGateOnWindowsWhenTaskkillFails(t *testing.T) {
	hang := bin() + " && echo after"
	timesOut := func(t *testing.T) {
		t.Helper()
		t.Setenv(helperEnv, "hang")
		started := time.Now()
		result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "hang", hang, 500 }), cwd(t), nil)
		elapsed := time.Since(started)
		pid, _ := pidIn(result.Output)
		defer killPid(pid)
		if result.Ok {
			t.Error("ok = true")
		}
		// Node's child.kill('SIGKILL') settles with a null code, which the
		// TypeScript reports as -1; Go's Kill leaves exit code 1 (ADR 0287).
		if result.ExitCode != -1 {
			t.Errorf("exitCode = %d, want -1", result.ExitCode)
		}
		if !strings.Contains(result.Output, `Gate "hang" timed out after 500ms.`) {
			t.Errorf("output = %q", result.Output)
		}
		if elapsed >= 10*time.Second {
			t.Errorf("elapsed = %v, want < 10s", elapsed)
		}
	}

	t.Run("still returns after timeout_ms when taskkill cannot be spawned", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Windows only: taskkill is how the tree is killed only there")
		}
		dir := tempDir(t, "kalfa-notaskkill-")
		withTaskkill(t, filepath.Join(dir, "taskkill.exe"))
		timesOut(t)
	})

	t.Run("still returns after timeout_ms when taskkill exits nonzero", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Windows only: taskkill is how the tree is killed only there")
		}
		// The test binary as taskkill: TestMain sees `/PID` and exits 1
		// without touching the tree.
		withTaskkill(t, testBinary)
		timesOut(t)
	})
}

// Review finding 20261203-124337:R1:3. The abort handler started a tree kill
// without recording the cancellation, so a gate that exited 0 before the
// kill reached it was reported as passing.
func TestRunGateAfterAnAbort(t *testing.T) {
	t.Run("does not pass a gate whose signal was already aborted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result := RunGate(ctx, gate(func(g *config.Gate) { g.Name, g.Run = "late", "echo ok" }), cwd(t), nil)
		if result.Ok {
			t.Error("ok = true")
		}
		if !strings.Contains(result.Output, `Gate "late" was aborted.`) {
			t.Errorf("output = %q", result.Output)
		}
	})

	t.Run("does not pass a gate that exits 0 after the abort but before the kill reaches it", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := RunGate(ctx, gate(func(g *config.Gate) { g.Name, g.Run = "quick", "echo ready" }), cwd(t), &GateObserver{
			OnOutput: func(config.Gate, string, string) { cancel() },
		})
		if result.Ok {
			t.Error("ok = true")
		}
		if !strings.Contains(result.Output, `Gate "quick" was aborted.`) {
			t.Errorf("output = %q", result.Output)
		}
	})

	// Review finding 20261203-134720:F1.4:1. The abort is held until the
	// shell has certainly exited 0: the gate's process hands its pipes to a
	// grandchild and exits; the grandchild waits for it to be gone, then
	// prints `late`, and only that aborts. The kill finds nothing left to
	// kill, so the real exit code 0 reaches RunGate, and only the
	// cancellation can fail the gate.
	t.Run("fails a gate aborted after its shell already exited 0, keeping exit code 0", func(t *testing.T) {
		t.Setenv(helperEnv, "handoff")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stdout := ""
		pid := 0
		defer func() { killPid(pid) }()
		result := RunGate(ctx, gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "late", bin(), 30_000 }), cwd(t), &GateObserver{
			OnOutput: func(_ config.Gate, stream, chunk string) {
				if stream != "stdout" {
					return
				}
				stdout += chunk
				if p, ok := pidIn(stdout); ok && pidRecord.MatchString(stdout) {
					pid = p
				}
				if lateRecord.MatchString(stdout) {
					cancel()
				}
			},
		})
		if ctx.Err() == nil {
			t.Error("ctx not cancelled")
		}
		if result.ExitCode != 0 {
			t.Errorf("exitCode = %d, want 0", result.ExitCode)
		}
		if result.Ok {
			t.Error("ok = true")
		}
		if !strings.Contains(result.Output, `Gate "late" was aborted.`) {
			t.Errorf("output = %q", result.Output)
		}
	})
}

// Review finding 20261203-124337:R1:2. When a descendant survives the shell
// and keeps stdout and stderr open, the drain settles the gate, and the
// calling process must exit well before its survivor does. A separate
// process runs the real RunGate.
//
// A Go process exits whatever pipes it still holds, so the Node failure mode
// (an event loop kept alive by open pipes) cannot happen here; the test
// still pins that RunGate returns within the bound and the harness exits 0.
func TestRunGateWithADescendantThatOutlivesTheShell(t *testing.T) {
	t.Run("releases the pipes so the calling process can exit", func(t *testing.T) {
		dir := tempDir(t, "kalfa-survivor-")
		// The harness's stdout is shared with the survivor, so it goes to a
		// file and only the harness's exit is waited for.
		outPath := filepath.Join(dir, "out.txt")
		outFile, err := os.Create(outPath)
		if err != nil {
			t.Fatal(err)
		}
		defer outFile.Close()
		harness := newHelperCmd("rungate")
		harness.Dir = cwd(t)
		harness.Stdout = outFile
		harness.Stderr = outFile
		started := time.Now()
		if err := harness.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			_ = harness.Wait()
			close(done)
		}()
		exited := -1
		finished := false
		select {
		case <-done:
			finished = true
			exited = harness.ProcessState.ExitCode()
		case <-time.After(40 * time.Second):
			_ = harness.Process.Kill()
			<-done
		}
		elapsed := time.Since(started)
		data, _ := os.ReadFile(outPath)
		out := string(data)
		var output string
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
				var r types.GateResult
				if err := jsonUnmarshal(line, &r); err == nil {
					output = r.Output
				}
				break
			}
		}
		pid, found := pidIn(output)
		defer killPid(pid)
		if !strings.Contains(out, `"name":"s"`) {
			t.Errorf("output = %q", out)
		}
		// The survivor's pid, so it is reaped rather than left running.
		if !found {
			t.Errorf("no pid in result output %q", output)
		}
		if !finished || exited != 0 {
			t.Errorf("harness exit = %d (finished %v), want 0", exited, finished)
		}
		if elapsed >= 20*time.Second {
			t.Errorf("elapsed = %v, want < 20s", elapsed)
		}
	})
}

// Review finding 20261203-124337:R1:4. Here the shell is gone while a
// test-owned descendant still holds the pipes, and only the exit + bounded
// drain path can settle the gate: it must return while that descendant is
// still running. POSIX: the shell backgrounds it and exits 0 on its own,
// long before timeout_ms. Windows: with no taskkill, only the shell is
// killed at timeout_ms and its grandchild keeps the pipes (ADR 0020).
func TestRunGateWhenTheShellExitsButADescendantKeepsThePipes(t *testing.T) {
	t.Run("returns through the drain before the descendant exits", func(t *testing.T) {
		t.Setenv(helperEnv, "survivor")
		win := runtime.GOOS == "windows"
		run := bin()
		timeoutMs := 30_000
		if win {
			timeoutMs = 1_000
			dir := tempDir(t, "kalfa-drain-")
			withTaskkill(t, filepath.Join(dir, "taskkill.exe"))
		} else {
			run += " &"
		}
		var mu sync.Mutex
		pid := 0
		seen := ""
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			killPid(pid)
		}()
		started := time.Now()
		results := make(chan types.GateResult, 1)
		go func() {
			results <- RunGate(context.Background(), gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "drain", run, timeoutMs }), cwd(t), &GateObserver{
				OnOutput: func(_ config.Gate, stream, chunk string) {
					mu.Lock()
					defer mu.Unlock()
					// stdout only, and only a whole newline-terminated
					// record: a digit prefix still waiting for the rest of
					// its chunk is not a pid (review finding
					// 20261203-134720:F1.9:2).
					if stream != "stdout" || pid != 0 {
						return
					}
					seen += chunk
					if pidRecord.MatchString(seen) {
						pid, _ = pidIn(seen)
					}
				},
			})
		}()
		var result types.GateResult
		select {
		case result = <-results:
		case <-time.After(20 * time.Second):
			t.Fatal("RunGate did not return before the deadline")
		}
		elapsed := time.Since(started)
		mu.Lock()
		got := pid
		mu.Unlock()
		if got == 0 {
			t.Fatalf("no pid seen; output %q", result.Output)
		}
		// The gate settled on the shell's exit plus the drain, not on the
		// pipes closing (the elapsed checks below), and then ended the
		// descendant that held them: RunGate kills the gate's whole process
		// group or job when the gate ends (ADR 0311). The kill is
		// asynchronous, so wait briefly for it to land.
		deadline := time.Now().Add(5 * time.Second)
		for alive(got) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if alive(got) {
			t.Errorf("descendant %d still alive after the gate ended", got)
		}
		if elapsed >= time.Duration(timeoutMs)*time.Millisecond+15*time.Second {
			t.Errorf("elapsed = %v", elapsed)
		}
		if !win {
			if !result.Ok {
				t.Errorf("ok = false: %q", result.Output)
			}
			if strings.Contains(result.Output, "timed out") {
				t.Errorf("output = %q", result.Output)
			}
			if elapsed >= time.Duration(timeoutMs)*time.Millisecond {
				t.Errorf("elapsed = %v, want < %dms", elapsed, timeoutMs)
			}
		}
	})
}

// Go-only: the environment the gate's child runs with.
func TestRunGateEnvironment(t *testing.T) {
	t.Run("sets CI, NO_COLOR and FORCE_COLOR over the caller's values", func(t *testing.T) {
		t.Setenv(helperEnv, "env")
		t.Setenv("CI", "0")
		t.Setenv("NO_COLOR", "")
		t.Setenv("FORCE_COLOR", "1")
		result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Run = bin() }), cwd(t), nil)
		if want := "CI=1 NO_COLOR=1 FORCE_COLOR=0"; result.Output != want {
			t.Errorf("output = %q, want %q", result.Output, want)
		}
	})
}

// Go-only: sinks, the observer's call order and the result's paths.
func TestRunGateObserver(t *testing.T) {
	t.Run("feeds each stream to its sink and closes both before onFinish", func(t *testing.T) {
		t.Setenv(helperEnv, "streams")
		var events []string
		var out, errOut string
		sinks := &GateSinks{
			Stdout: Sink{Path: "out.log", Write: func(c string) { out += c }, Close: func() { events = append(events, "close stdout") }},
			Stderr: Sink{Path: "err.log", Write: func(c string) { errOut += c }, Close: func() { events = append(events, "close stderr") }},
		}
		var finished types.GateResult
		result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Run = bin() }), cwd(t), &GateObserver{
			Sinks:    func(config.Gate) *GateSinks { events = append(events, "sinks"); return sinks },
			OnStart:  func(config.Gate) { events = append(events, "start") },
			OnFinish: func(r types.GateResult) { events = append(events, "finish"); finished = r },
		})
		if want := []string{"sinks", "start", "close stdout", "close stderr", "finish"}; !reflect.DeepEqual(events, want) {
			t.Errorf("events = %v, want %v", events, want)
		}
		if out != "out" || errOut != "err" {
			t.Errorf("sinks got %q and %q", out, errOut)
		}
		if result.Output != "outerr" {
			t.Errorf("output = %q, want outerr", result.Output)
		}
		if result.StdoutPath == nil || *result.StdoutPath != "out.log" || result.StderrPath == nil || *result.StderrPath != "err.log" {
			t.Errorf("paths = %v, %v", result.StdoutPath, result.StderrPath)
		}
		if !reflect.DeepEqual(finished, result) {
			t.Errorf("onFinish got %+v, want %+v", finished, result)
		}
	})

	t.Run("reports a gate that could not be started", func(t *testing.T) {
		missing := filepath.Join(tempDir(t, "kalfa-gate-cwd-"), "missing")
		result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Name = "nostart" }), missing, nil)
		if result.Ok || result.ExitCode != -1 {
			t.Errorf("result = %+v", result)
		}
		if !strings.HasPrefix(result.Output, `Gate "nostart" could not be started: `) {
			t.Errorf("output = %q", result.Output)
		}
	})
}

// Go-only: the incremental decoder, on the writer the real path uses.
func TestStreamWriterDecoding(t *testing.T) {
	cases := []struct {
		name   string
		writes []string
		want   string
	}{
		{"holds back a split four-byte character", []string{"x\xf0\x9f", "\x98\x80y"}, "x\U0001F600y"},
		{"replaces an invalid byte with one U+FFFD", []string{"a\xffb"}, "a\uFFFDb"},
		{"replaces a truncated sequence followed by ASCII with one U+FFFD", []string{"\xe2\x82", "a"}, "\uFFFDa"},
		{"flushes an unfinished sequence at the end as one U+FFFD", []string{"a\xe2\x82"}, "a\uFFFD"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run := &shellRun{}
			w := &streamWriter{run: run, stream: "stdout"}
			for _, s := range c.writes {
				_, _ = w.Write([]byte(s))
			}
			w.flush()
			if run.output.String() != c.want {
				t.Errorf("output = %q, want %q", run.output.String(), c.want)
			}
		})
	}
}

// docs/HANDOFF.md H3c 'Processes outlive their attempt' (ADR 0311). The gate
// starts a background command and exits 0; once RunGate returns, that
// command is gone with the rest of the gate's job object or process group.
func TestRunGateEndsWhatTheGateLeftRunning(t *testing.T) {
	t.Setenv(helperEnv, "background")
	result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Name, g.Run, g.TimeoutMs = "bg", bin(), 30_000 }), cwd(t), nil)
	pid, ok := pidIn(result.Output)
	if !ok {
		t.Fatalf("no pid in output %q", result.Output)
	}
	defer killPid(pid)
	if !result.Ok || result.ExitCode != 0 {
		t.Fatalf("ok = %v, exitCode = %d, want a pass\n%s", result.Ok, result.ExitCode, result.Output)
	}
	if !settleDeath(pid) {
		t.Errorf("background command %d outlived the gate", pid)
	}
}
