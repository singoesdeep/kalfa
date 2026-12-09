package followup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The fixture helpers at the top of tests/followup.test.ts (lines 1-149).
//
// W4. Non-blocking findings landed silently and nothing carried them forward.
//
// Every test builds its own repository in a temp dir: a .kalfa/ with a run
// state, a journal and per-attempt review.findings.json artifacts.
//
// The TypeScript run() helper, which calls followup(), is not here: followup
// is ported by a later task, which adds it.

const RUN = "20261201-120000"

// obj is an object literal whose keys keep their written order, so fixture
// files are written as JSON.stringify writes the TypeScript literals.
type obj []kv

type kv struct {
	k string
	v any
}

func (o obj) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := marshal(p.k)
		if err != nil {
			return nil, err
		}
		v, err := marshal(p.v)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// stringify is JSON.stringify(v, null, 2).
func stringify(t *testing.T, v any) string {
	t.Helper()
	raw, err := marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// fixture is one test's repository.
type fixture struct {
	t   *testing.T
	dir string
}

// write writes content (a string as is, anything else as indented JSON with
// a newline) to rel under the fixture, making its directory.
func (f *fixture) write(rel string, content any) {
	f.t.Helper()
	p := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	text, ok := content.(string)
	if !ok {
		text = stringify(f.t, content) + "\n"
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read(rel string) string {
	f.t.Helper()
	text, err := os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(rel)))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(text)
}

// attempt is the repo-relative artifact directory of a task's attempt.
func attempt(task string, n int) string {
	return ".kalfa/runs/" + RUN + "/artifacts/" + task + "/" + strconv.Itoa(n)
}

var runPlan = obj{
	{"version", 1},
	{"goal", "Build the thing"},
	{"tasks", []any{
		obj{{"id", "T1"}, {"title", "runner"}},
		obj{{"id", "T2"}, {"title", "cli"}},
		obj{{"id", "T3"}, {"title", "docs"}},
	}},
}

// runState is the TypeScript state(runId, extra): a finished run whose three
// tasks are done. extra keys replace or follow the defaults.
func runState(runID string, extra ...kv) obj {
	task := func(id string) obj {
		return obj{{"id", id}, {"status", "done"}, {"attempts", []any{}}, {"costUsd", 0}, {"durationMs", 0}}
	}
	out := obj{
		{"schemaVersion", 2},
		{"runId", runID},
		{"startedAt", "2026-12-01T12:00:00.000Z"},
		{"finishedAt", "2026-12-01T13:00:00.000Z"},
		{"planPath", "kalfa.plan.json"},
		{"tasks", obj{{"T1", task("T1")}, {"T2", task("T2")}, {"T3", task("T3")}}},
		{"replans", []any{}},
	}
	for _, e := range extra {
		replaced := false
		for i := range out {
			if out[i].k == e.k {
				out[i].v = e.v
				replaced = true
			}
		}
		if !replaced {
			out = append(out, e)
		}
	}
	return out
}

func (f *fixture) build() {
	f.write(".kalfa/.gitignore", "*\n")
	f.write(".kalfa/state.json", runState(RUN))
	// The plan the run executed is still in place, as it is after a real run.
	f.write("kalfa.plan.json", runPlan)

	// T1: two reviewed attempts. Only the last one counts.
	f.write(attempt("T1", 1)+"/review.findings.json", obj{
		{"findings", []any{obj{{"severity", "blocker"}, {"summary", "stale finding from attempt 1"}, {"file", "src/runner/old.ts"}}}},
		{"discarded", []any{}},
	})
	f.write(attempt("T1", 2)+"/review.findings.json", obj{
		{"findings", []any{
			obj{
				{"severity", "major"},
				{"summary", "Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)"},
				{"file", "src/runner/lanes.ts"},
				{"line", 42},
				{"suggestion", "Follow ADR-0007"},
			},
			obj{
				{"severity", "major"},
				{"summary", "claims a change the diff does not have"},
				{"file", "src/runner/ghost.ts"},
				{"check", obj{{"status", "unsupported"}, {"reason", "not in the diff"}}},
			},
			obj{{"severity", "minor"}, {"summary", "retry count is off by one"}, {"file", `src\runner\runner.ts`}, {"line", 7}},
		}},
		{"discarded", []any{obj{{"severity", "major"}, {"summary", "claims a change the diff does not have"}, {"file", "src/runner/ghost.ts"}}}},
	})
	// A later attempt that never reached review: not "reviewed", so skipped.
	f.write(attempt("T1", 3)+"/builder.stdout.log", "killed\n")

	// T2: attempts 2 and 10 — numeric order, not string order.
	f.write(attempt("T2", 2)+"/review.findings.json", obj{
		{"findings", []any{obj{{"severity", "blocker"}, {"summary", "old"}, {"file", "src/cli/old.ts"}}}},
	})
	f.write(attempt("T2", 10)+"/review.findings.json", obj{
		{"findings", []any{obj{
			{"severity", "major"},
			{"summary", "status reads the lock wrong; the fix belongs in src/runner/lanes.ts too"},
			{"file", "src/cli/main.ts"},
			{"line", 300},
		}}},
	})

	// T3: a finding with no file.
	f.write(attempt("T3", 1)+"/review.findings.json", obj{
		{"findings", []any{obj{{"severity", "minor"}, {"summary", "README never mentions followup"}, {"file", nil}, {"line", nil}}}},
	})

	// The T1 records were renumbered when it landed: 0007 -> 0009.
	pair := func(from, to string) []any { return []any{obj{{"from", from}, {"to", to}}} }
	events := []obj{
		{{"at", "x"}, {"runId", RUN}, {"type", "adrs_renumbered"}, {"taskId", "T1"}, {"attempt", 2}, {"renumbered", pair("0007-cache.md", "0009-cache.md")}},
		// Another run's renumbering of a task with the same id must not apply.
		{{"at", "x"}, {"runId", "other-run"}, {"type", "adrs_renumbered"}, {"taskId", "T1"}, {"attempt", 2}, {"renumbered", pair("0007-cache.md", "0042-cache.md")}},
		// Nor another task's in this run.
		{{"at", "x"}, {"runId", RUN}, {"type", "adrs_renumbered"}, {"taskId", "T2"}, {"attempt", 10}, {"renumbered", pair("0003-x.md", "0005-x.md")}},
	}
	lines := make([]string, len(events))
	for i, e := range events {
		raw, err := marshal(e)
		if err != nil {
			f.t.Fatal(err)
		}
		lines[i] = string(raw)
	}
	f.write(".kalfa/journal.jsonl", strings.Join(lines, "\n")+"\nnot json\n")
}

// newFixture is beforeEach: a fresh temp repository with the fixture built.
// t.TempDir is the afterEach.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir()}
	f.build()
	return f
}
