package audit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/process"
)

// Machine stays nil in every test: a real slot may be held by a real run.

// check runs one candidate.
func check(t *testing.T, c Candidate, opts RunOptions) (CheckResult, SetupResult) {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = tempDir(t)
	}
	results, setup, err := RunChecks(context.Background(), []Candidate{c}, opts)
	if err != nil || len(results) != 1 {
		t.Fatalf("results %+v, error %v", results, err)
	}
	return results[0], setup
}

// runs is how often a stub with mark=path ran.
func runs(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "ran")
}

func TestRunChecksPassingAndFailing(t *testing.T) {
	dir, logs := tempDir(t), filepath.Join(tempDir(t), "logs")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	candidates := []Candidate{
		{Kind: KindBuild, Dir: "sub", Run: stubCommand(t, "mark=here", "split=built it", "say=fine")},
		{Kind: KindTest, Run: stubCommand(t, "say=out", "err=broken", "exit=3")},
	}
	results, setup, err := RunChecks(context.Background(), candidates, RunOptions{Dir: dir, LogDir: logs, Flaky: true})
	if err != nil || len(results) != 2 {
		t.Fatalf("results %+v, error %v", results, err)
	}
	if setup.Ran || setup.Commands == nil {
		t.Errorf("setup = %+v", setup)
	}
	passed, failed := results[0], results[1]
	if passed.Outcome != OutcomePassed || passed.ExitCode != 0 || !strings.Contains(passed.Tail, "built it") {
		t.Errorf("passed = %+v", passed)
	}
	if passed.DurationMs < 200 {
		t.Errorf("duration = %d ms, but the stub pauses for 200", passed.DurationMs)
	}
	if runs(t, filepath.Join(dir, "sub", "here")) != 1 {
		t.Error("the check did not run once in its directory")
	}
	if failed.Outcome != OutcomeFailed || failed.ExitCode != 3 ||
		!strings.Contains(failed.Tail, "out") || !strings.Contains(failed.Tail, "broken") {
		t.Errorf("failed = %+v", failed)
	}
	equal(t, "log paths", failed.LogPaths, []string{
		filepath.Join(logs, "02-test.stdout.log"), filepath.Join(logs, "02-test.stderr.log"),
	})
	for i, want := range []string{"out", "broken"} {
		data, err := os.ReadFile(failed.LogPaths[i])
		if err != nil || strings.TrimSpace(string(data)) != want {
			t.Errorf("log %d = %q, %v", i, data, err)
		}
	}
}

func TestRunChecksMissingTool(t *testing.T) {
	const tool = "kalfa-no-such-tool"
	dir := tempDir(t)
	marker := filepath.Join(dir, "marker")
	run := tool + " || " + stubCommand(t, "mark="+marker)
	r, _ := check(t, Candidate{Kind: KindLint, Run: run}, RunOptions{Dir: dir, LogDir: filepath.Join(dir, "logs")})
	if r.Outcome != OutcomeMissingTool || r.Tool != tool || r.ExitCode != -1 {
		t.Errorf("result = %+v", r)
	}
	if runs(t, marker) != 0 || present(filepath.Join(dir, "logs")) {
		t.Error("the command was started")
	}

	r, _ = check(t, Candidate{Kind: KindLint, Run: "exit 4"}, RunOptions{})
	if r.Outcome != OutcomeFailed || r.ExitCode != 4 {
		t.Errorf("shell builtin: %+v", r)
	}
}

func TestToolInTheCurrentDirectory(t *testing.T) {
	dir := tempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "kalfa-wrapper.bat"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := toolExists("kalfa-wrapper", dir); got != (runtime.GOOS == "windows") {
		t.Errorf("toolExists = %v", got)
	}
}

func TestRunChecksFlaky(t *testing.T) {
	dir := tempDir(t)
	candidate := func(kind Kind, name string) Candidate {
		return Candidate{Kind: kind, Run: stubCommand(t,
			"mark="+filepath.Join(dir, name+"-runs"), "flaky="+filepath.Join(dir, name))}
	}

	logs := filepath.Join(dir, "logs")
	r, _ := check(t, candidate(KindTest, "on"), RunOptions{Flaky: true, LogDir: logs})
	if r.Outcome != OutcomeFlaky || !r.Rerun || r.ExitCode != 1 || !strings.Contains(r.Tail, "filler") {
		t.Errorf("flaky = %+v", r)
	}
	if strings.Contains(r.Tail, "TestFlaky") {
		t.Error("the tail holds the test's name, so this does not show that the full output is read")
	}
	equal(t, "flaky tests", r.FlakyTests, []string{"TestFlaky"})
	equal(t, "log paths", r.LogPaths, []string{
		filepath.Join(logs, "01-test.stdout.log"), filepath.Join(logs, "01-test.stderr.log"),
		filepath.Join(logs, "01-test-rerun.stdout.log"), filepath.Join(logs, "01-test-rerun.stderr.log"),
	})

	r, _ = check(t, candidate(KindTest, "off"), RunOptions{})
	if r.Outcome != OutcomePassed || r.Rerun || runs(t, filepath.Join(dir, "off-runs")) != 1 {
		t.Errorf("Flaky off: %+v", r)
	}
	r, _ = check(t, candidate(KindBuild, "build"), RunOptions{Flaky: true})
	if r.Outcome != OutcomePassed || runs(t, filepath.Join(dir, "build-runs")) != 1 {
		t.Errorf("a build: %+v", r)
	}

	steady := filepath.Join(dir, "steady")
	r, _ = check(t, Candidate{Kind: KindTest, Run: stubCommand(t, "mark="+steady)}, RunOptions{Flaky: true})
	if r.Outcome != OutcomePassed || !r.Rerun || runs(t, steady) != 2 {
		t.Errorf("a steady test: %+v", r)
	}
}

func TestMeasureKeepsTheLargerRun(t *testing.T) {
	var r CheckResult
	for _, e := range []execution{{durationMs: 5}, {durationMs: 9}, {durationMs: 7}} {
		e.exit.PeakMemoryBytes = uint64(20 - e.durationMs)
		r.measure(e)
	}
	if r.DurationMs != 9 || r.PeakMemoryBytes != 15 {
		t.Errorf("result = %+v", r)
	}
}

func TestShouldRerun(t *testing.T) {
	for _, tc := range []struct {
		kind    Kind
		passed  bool
		d       time.Duration
		enabled bool
		want    bool
	}{
		{KindTest, true, time.Second, true, true},
		{KindTest, true, 10*time.Minute - 1, true, true},
		{KindTest, true, 10 * time.Minute, true, false},
		{KindTest, false, time.Second, true, false},
		{KindTest, true, time.Second, false, false},
		{KindE2E, true, time.Second, true, false},
	} {
		if got := shouldRerun(tc.kind, tc.passed, tc.d, tc.enabled); got != tc.want {
			t.Errorf("shouldRerun(%s, %v, %s, %v) = %v", tc.kind, tc.passed, tc.d, tc.enabled, got)
		}
	}
}

func TestRunChecksTimeout(t *testing.T) {
	c := Candidate{Kind: KindTest, Run: stubCommand(t, "say=started", "hang")}
	r, _ := check(t, c, RunOptions{Timeout: 2 * time.Second, Flaky: true})
	if r.Outcome != OutcomeTimedOut || r.DurationMs < 2000 {
		t.Errorf("result = %+v", r)
	}
}

func TestRunChecksNeedsSetup(t *testing.T) {
	stubOnPath(t, "npm")
	c := Candidate{Kind: KindTest, Run: "npm exit=1"}
	good, bad := stubCommand(t), stubCommand(t, "say=no network", "exit=1")

	r, setup := check(t, c, RunOptions{Install: []string{"npm ci"}})
	if r.Outcome != OutcomeNeedsSetup || r.ExitCode != 1 || setup.Ran {
		t.Errorf("without setup: %+v, %+v", r, setup)
	}
	r, setup = check(t, c, RunOptions{Install: []string{bad, good}, Setup: true})
	if r.Outcome != OutcomeNeedsSetup || !setup.Ran || setup.Ok || setup.Tail != "no network" {
		t.Errorf("failed setup: %+v, %+v", r, setup)
	}
	r, setup = check(t, c, RunOptions{Install: []string{good}, Setup: true})
	if r.Outcome != OutcomeFailed || !setup.Ok {
		t.Errorf("after setup: %+v, %+v", r, setup)
	}
	if r, _ = check(t, c, RunOptions{}); r.Outcome != OutcomeFailed {
		t.Errorf("nothing to install: %+v", r)
	}
	other := Candidate{Kind: KindTest, Run: bad}
	if r, _ = check(t, other, RunOptions{Install: []string{"npm ci"}}); r.Outcome != OutcomeFailed {
		t.Errorf("another program: %+v", r)
	}
}

func TestRunChecksSetup(t *testing.T) {
	dir := tempDir(t)
	first, second, third := filepath.Join(dir, "1"), filepath.Join(dir, "2"), filepath.Join(dir, "3")
	install := []string{
		stubCommand(t, "mark="+first),
		stubCommand(t, "mark="+second, "exit=1"),
		stubCommand(t, "mark="+third),
	}
	var shown []string
	opts := RunOptions{Dir: dir, Install: install, Progress: func(line string) {
		for i, command := range install {
			if !strings.Contains(line, command) {
				continue
			}
			shown = append(shown, command)
			if runs(t, filepath.Join(dir, string(rune('1'+i)))) != 0 {
				t.Errorf("%s ran before it was shown", command)
			}
		}
	}}

	_, setup, err := RunChecks(context.Background(), nil, opts)
	if err != nil || setup.Ran || setup.Ok || len(shown) != 0 || runs(t, first) != 0 {
		t.Errorf("without Setup: %+v, %v, shown %v", setup, err, shown)
	}
	equal(t, "commands", setup.Commands, install)

	opts.Setup = true
	_, setup, err = RunChecks(context.Background(), nil, opts)
	if err != nil || !setup.Ran || setup.Ok {
		t.Errorf("with Setup: %+v, %v", setup, err)
	}
	equal(t, "shown", shown, install[:2])
	if runs(t, first) != 1 || runs(t, second) != 1 || runs(t, third) != 0 {
		t.Error("the commands did not run in order up to the first failure")
	}
}

func TestRunChecksOffline(t *testing.T) {
	var outside []string
	for _, entry := range offlineEnv {
		name, _, _ := strings.Cut(entry, "=")
		t.Setenv(name, "outside")
		outside = append(outside, name+"=outside")
	}
	env := stubCommand(t, "env")
	c := Candidate{Kind: KindBuild, Run: env}
	lines := func(tail string) []string { return strings.Fields(tail) }

	r, _ := check(t, c, RunOptions{Install: []string{env}})
	equal(t, "without Setup", lines(r.Tail), []string{
		"GOPROXY=off", "GOTOOLCHAIN=local", "CARGO_NET_OFFLINE=true",
		"npm_config_offline=true", "UV_OFFLINE=1", "PIP_NO_INDEX=1",
	})
	r, setup := check(t, c, RunOptions{Install: []string{env}, Setup: true})
	equal(t, "with Setup", lines(r.Tail), outside)
	equal(t, "during setup", lines(setup.Tail), outside)
}

func TestRunChecksRedacts(t *testing.T) {
	c := Candidate{Kind: KindBuild, Run: stubCommand(t, "split=key hunter2hunter2 end")}
	opts := RunOptions{LogDir: tempDir(t), Redact: func(s string) string {
		return strings.ReplaceAll(s, "hunter2hunter2", "[redacted]")
	}}
	r, _ := check(t, c, opts)
	log, err := os.ReadFile(r.LogPaths[0])
	if err != nil {
		t.Fatal(err)
	}
	for what, got := range map[string]string{"tail": r.Tail, "log": strings.TrimSpace(string(log))} {
		if got != "key [redacted] end" {
			t.Errorf("%s = %q", what, got)
		}
	}
}

func TestLineWriter(t *testing.T) {
	var merged strings.Builder
	redact := func(s string) string { return strings.ReplaceAll(s, "secret", "***") }
	out := &lineWriter{redact: redact, merged: &merged}
	err := &lineWriter{redact: redact, merged: &merged}
	out.write("a sec")
	err.write("warning\n")
	out.write("ret\r\n\nthe sec")
	out.write("ret")
	out.flush()
	err.flush()
	equal(t, "merged", merged.String(), "warning\na ***\r\n\nthe ***")
}

func TestRunChecksCancelled(t *testing.T) {
	dir := tempDir(t)
	started, after := filepath.Join(dir, "started"), filepath.Join(dir, "after")
	candidates := []Candidate{
		{Kind: KindBuild, Run: stubCommand(t)},
		{Kind: KindTest, Run: stubCommand(t, "mark="+started, "hang")},
		{Kind: KindE2E, Run: stubCommand(t, "mark="+after)},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil && !present(started) {
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	begin := time.Now()
	results, _, err := RunChecks(ctx, candidates, RunOptions{Dir: dir})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	if len(results) != 1 || results[0].Outcome != OutcomePassed {
		t.Errorf("results = %+v", results)
	}
	if time.Since(begin) > 45*time.Second {
		t.Error("the running command was waited for")
	}
	if present(after) {
		t.Error("the next check ran")
	}
}

func TestLaneReportsTheSlotHolder(t *testing.T) {
	var lines []string
	lane := RunOptions{Repo: "here", Progress: func(s string) { lines = append(lines, s) }}.lane()
	if lane.Parallel != 1 || lane.Holder.PID != os.Getpid() || lane.Holder.Repo != "here" || lane.Holder.RunID != "audit" {
		t.Errorf("lane = %+v", lane)
	}
	holders := []process.GateSlotHolder{{PID: 12, Repo: "elsewhere", Gate: "slow"}}
	lane.OnMachineWait(config.Gate{Name: "test"}, holders, 1)
	if len(lines) != 1 || !strings.Contains(lines[0], process.DescribeGateSlotHolders(holders)) {
		t.Errorf("progress = %q", lines)
	}
}

func TestFailedTests(t *testing.T) {
	output := strings.Join([]string{
		"=== RUN   TestB",
		"--- FAIL: TestB (0.01s)",
		"    --- FAIL: TestB/a_case (0.00s)\r",
		"--- PASS: TestC (0.00s)",
		"FAIL",
		"FAIL\tgithub.com/x/y\t0.2s",
		"FAILED tests/test_a.py::test_one[a b] - assert 1 == 2",
		"\x1b[31mFAILED\x1b[0m tests/test_a.py::\x1b[1mTestX::test_two\x1b[0m",
		"test mod::works ... ok",
		"test mod::breaks ... FAILED",
		"test result: FAILED. 1 passed; 1 failed",
		"\x1b[41m\x1b[1m FAIL \x1b[22m\x1b[49m src/a.test.ts\x1b[2m > \x1b[22msuite > name",
		"--- FAIL: TestB (0.01s)",
	}, "\n")
	equal(t, "failed tests", failedTests(output), []string{
		"TestB", "TestB/a_case", "mod::breaks", "src/a.test.ts > suite > name",
		"tests/test_a.py::TestX::test_two", "tests/test_a.py::test_one[a b]",
	})
	equal(t, "nothing", failedTests("ok"), []string{})
}

func TestCheckResultJSON(t *testing.T) {
	r, _ := check(t, Candidate{Kind: KindTest, Run: stubCommand(t), Sources: []Source{}}, RunOptions{})
	r.Candidate.Run, r.DurationMs = "x", 7
	for peak, field := range map[uint64]string{0: "", 9: `"peakMemoryBytes":9,`} {
		r.PeakMemoryBytes = peak
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "json", string(data), `{"candidate":{"kind":"test","run":"x","sources":[]},"outcome":"passed",`+
			`"exitCode":0,"durationMs":7,`+field+`"tail":"","flakyTests":[],"logPaths":[]}`)
	}
}
