package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

var fixedNow = time.Date(2026, 12, 8, 21, 49, 33, 123456789, time.UTC)

func fixedJournal(t *testing.T, cwd string, redactor *state.Redactor) *Journal {
	t.Helper()
	if redactor == nil {
		redactor = state.NewRedactor(nil, nil)
	}
	j, err := New(cwd, "r1", "", redactor, nil)
	if err != nil {
		t.Fatal(err)
	}
	j.now = func() time.Time { return fixedNow }
	return j
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPath(t *testing.T) {
	cwd := t.TempDir()
	j := fixedJournal(t, cwd, nil)
	if want := filepath.Join(cwd, ".kalfa", "journal.jsonl"); j.Path() != want {
		t.Fatalf("Path = %s, want %s", j.Path(), want)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".kalfa", ".gitignore")); err != nil {
		t.Fatalf("state directory not ensured: %v", err)
	}
	other, err := New(cwd, "r1", "state", state.NewRedactor(nil, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cwd, "state", "journal.jsonl"); other.Path() != want {
		t.Fatalf("Path = %s, want %s", other.Path(), want)
	}
}

func TestEventFieldOrder(t *testing.T) {
	cases := []struct {
		name   string
		fields []Field
		want   string
	}{
		{"at, runId and type come first, then the fields in order",
			[]Field{{"taskId", "T1"}, {"attempt", 2}, {"phase", "builder"}},
			`{"at":"2026-12-08T21:49:33.123Z","runId":"r1","type":"phase","taskId":"T1","attempt":2,"phase":"builder"}`},
		{"a field overriding at, runId or type keeps its position and takes its value",
			[]Field{{"x", 1}, {"type", "other"}, {"runId", "r2"}},
			`{"at":"2026-12-08T21:49:33.123Z","runId":"r2","type":"other","x":1}`},
		{"a repeated field keeps its first position and takes its last value",
			[]Field{{"a", 1}, {"b", 2}, {"a", 3}},
			`{"at":"2026-12-08T21:49:33.123Z","runId":"r1","type":"phase","a":3,"b":2}`},
		{"integer-like keys come first in ascending order",
			[]Field{{"z", 0}, {"10", "b"}, {"2", "a"}, {"01", "c"}},
			`{"2":"a","10":"b","at":"2026-12-08T21:49:33.123Z","runId":"r1","type":"phase","z":0,"01":"c"}`},
		{"values serialize as JSON.stringify: no HTML escaping, JavaScript numbers",
			[]Field{{"html", "<a&b>"}, {"big", 1e21}, {"small", 1e-7}, {"nil", nil}, {"list", []any{1.5, true}}},
			`{"at":"2026-12-08T21:49:33.123Z","runId":"r1","type":"phase","html":"<a&b>","big":1e+21,"small":1e-7,"nil":null,"list":[1.5,true]}`},
		{"struct fields keep their declaration order",
			[]Field{{"gate", struct {
				Name string `json:"name"`
				OK   bool   `json:"ok"`
			}{"test", false}}},
			`{"at":"2026-12-08T21:49:33.123Z","runId":"r1","type":"phase","gate":{"name":"test","ok":false}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := fixedJournal(t, t.TempDir(), nil)
			var streamed []map[string]any
			j.onEvent = func(e map[string]any) { streamed = append(streamed, e) }
			if err := j.Event("phase", c.fields...); err != nil {
				t.Fatal(err)
			}
			if got := readText(t, j.Path()); got != c.want+"\n" {
				t.Fatalf("line = %s, want %s", got, c.want)
			}
			if len(streamed) != 1 {
				t.Fatalf("streamed %d events", len(streamed))
			}
		})
	}

	t.Run("a value encoding/json cannot marshal is an error and writes nothing", func(t *testing.T) {
		j := fixedJournal(t, t.TempDir(), nil)
		if err := j.Event("phase", Field{"c", make(chan int)}); err == nil {
			t.Fatal("no error")
		}
		if _, err := os.Stat(j.Path()); err == nil {
			t.Fatal("a line was written")
		}
	})

	// Review finding 20261208-214933 T6: a *jsstr.Object field holding a value
	// outside Parse's form panicked in Encode instead of returning an error.
	t.Run("an Object field holding a value outside Parse's form is an error and writes nothing", func(t *testing.T) {
		j := fixedJournal(t, t.TempDir(), nil)
		for _, bad := range []any{int64(1), struct{ A int }{1}, []string{"x"}} {
			obj := jsstr.NewObject()
			obj.Set("k", bad)
			if err := j.Event("phase", Field{"o", obj}); err == nil {
				t.Fatalf("%T: no error", bad)
			}
		}
		if _, err := os.Stat(j.Path()); err == nil {
			t.Fatal("a line was written")
		}
	})
}

func TestEventAppendsAndReadsBack(t *testing.T) {
	j := fixedJournal(t, t.TempDir(), nil)
	for _, typ := range []string{"run_start", "phase", "run_end"} {
		if err := j.Event(typ, Field{"n", 1}); err != nil {
			t.Fatal(err)
		}
	}
	events := j.Read()
	if len(events) != 3 {
		t.Fatalf("Read = %v", events)
	}
	for i, typ := range []string{"run_start", "phase", "run_end"} {
		if events[i]["type"] != typ || events[i]["runId"] != "r1" || events[i]["n"] != float64(1) {
			t.Errorf("event %d = %v", i, events[i])
		}
	}
}

func TestRead(t *testing.T) {
	t.Run("a missing journal reads as no events", func(t *testing.T) {
		j := fixedJournal(t, t.TempDir(), nil)
		events := j.Read()
		if events == nil || len(events) != 0 {
			t.Fatalf("Read = %#v, want an empty slice", events)
		}
	})

	t.Run("skips blank, unparseable and non-object lines", func(t *testing.T) {
		j := fixedJournal(t, t.TempDir(), nil)
		body := "{\"type\":\"a\"}\n\n   \n{not json\n5\nnull\n{\"type\":\"b\"}\r\n"
		if err := os.WriteFile(j.Path(), []byte(body), 0o666); err != nil {
			t.Fatal(err)
		}
		events := j.Read()
		if len(events) != 2 || events[0]["type"] != "a" || events[1]["type"] != "b" {
			t.Fatalf("Read = %v", events)
		}
	})
}

func TestObservability(t *testing.T) {
	// tests/observability.test.ts exercises this through ArtifactStore; the
	// journal makes the same promise for every event line.
	t.Run("redacts on the way to disk and says that it did", func(t *testing.T) {
		j := fixedJournal(t, t.TempDir(), state.NewRedactor(nil, []string{"NPM_TOKEN=abcdefgh12345678"}))
		var streamed []map[string]any
		j.onEvent = func(e map[string]any) { streamed = append(streamed, e) }
		if err := j.Event("output", Field{"chunk", "using abcdefgh12345678 to publish"}); err != nil {
			t.Fatal(err)
		}
		text := readText(t, j.Path())
		if strings.Contains(text, "abcdefgh12345678") {
			t.Fatalf("secret on disk: %s", text)
		}
		if !strings.Contains(text, `"chunk":"using [redacted:NPM_TOKEN] to publish"`) {
			t.Fatalf("redaction not marked: %s", text)
		}
		if len(streamed) != 1 || streamed[0]["chunk"] != "using [redacted:NPM_TOKEN] to publish" {
			t.Fatalf("streamed %v", streamed)
		}
	})

	// tests/auto-cli.test.ts, at the journal level.
	t.Run("keeps the chain journal valid when a redaction pattern matches a whole serialized field", func(t *testing.T) {
		r := journalWith(t, "c1", []string{`"max_rounds":\d+`})
		if err := r.journal.Event("auto_start", Field{"chainId", "c1"}, Field{"settings", json.RawMessage(`{"max_rounds":6,"x":1}`)}); err != nil {
			t.Fatal(err)
		}
		if err := r.journal.Event("auto_end", Field{"reason", "converged"}); err != nil {
			t.Fatal(err)
		}
		events := r.journal.Read()
		if len(events) != 2 {
			t.Fatalf("Read = %v (disk %s)", events, r.disk(t))
		}
		matchObject(t, events[0], map[string]any{
			"chainId": "c1", "settings": map[string]any{"max_rounds": "[redacted]", "x": float64(1)},
		})
		if regexp.MustCompile(`"max_rounds":\d`).MatchString(r.disk(t)) {
			t.Fatalf("max_rounds on disk: %s", r.disk(t))
		}
		matchObject(t, events[1], map[string]any{"type": "auto_end", "reason": "converged"})
		if len(r.streamed) != 2 {
			t.Fatalf("streamed %v", r.streamed)
		}
	})

	t.Run("a nil redactor is the default Redactor over this process's environment", func(t *testing.T) {
		t.Setenv("KALFA_JOURNAL_TEST_TOKEN", "zyxwvut987654321")
		j, err := New(t.TempDir(), "r1", "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Event("x", Field{"v", "zyxwvut987654321"}, Field{"k", "sk-abcdefghijklmnopqrstuv"}); err != nil {
			t.Fatal(err)
		}
		text := readText(t, j.Path())
		if strings.Contains(text, "zyxwvut987654321") || strings.Contains(text, "sk-abcdefghijklmnopqrstuv") {
			t.Fatalf("secret on disk: %s", text)
		}
	})
}

const blockedHeading = "# Blocked\n\nTasks Kalfa would not finish on its own. These need you.\n"

func TestRecordBlocked(t *testing.T) {
	t.Run("writes the heading once, then one entry per call", func(t *testing.T) {
		cwd := t.TempDir()
		j := fixedJournal(t, cwd, nil)
		if err := j.RecordBlocked("T1", "First", "needs a credential", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := j.RecordBlocked("T2", "Second", "gate failed", "line 1\nline 2", ""); err != nil {
			t.Fatal(err)
		}
		want := blockedHeading +
			"\n## T1: First\n- **When:** 2026-12-08T21:49:33.123Z\n- **Reason:** needs a credential\n" +
			"\n## T2: Second\n- **When:** 2026-12-08T21:49:33.123Z\n- **Reason:** gate failed\n\n```\nline 1\nline 2\n```\n"
		if got := readText(t, filepath.Join(cwd, "BLOCKED.md")); got != want {
			t.Fatalf("BLOCKED.md =\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("cuts detail at 4000 UTF-16 units", func(t *testing.T) {
		cwd := t.TempDir()
		j := fixedJournal(t, cwd, nil)
		if err := j.RecordBlocked("T1", "t", "r", strings.Repeat("a", 4001), ""); err != nil {
			t.Fatal(err)
		}
		text := readText(t, filepath.Join(cwd, "BLOCKED.md"))
		if !strings.Contains(text, "```\n"+strings.Repeat("a", 4000)+"\n```\n") {
			t.Fatalf("detail not cut at 4000 units: %d bytes", len(text))
		}
	})

	t.Run("a surrogate pair straddling the cut keeps only its high half, as U+FFFD", func(t *testing.T) {
		cwd := t.TempDir()
		j := fixedJournal(t, cwd, nil)
		if err := j.RecordBlocked("T1", "t", "r", strings.Repeat("a", 3999)+"😀tail", ""); err != nil {
			t.Fatal(err)
		}
		text := readText(t, filepath.Join(cwd, "BLOCKED.md"))
		if !strings.Contains(text, "```\n"+strings.Repeat("a", 3999)+"�\n```\n") {
			t.Fatalf("detail cut wrong: %q", text[len(text)-20:])
		}
	})

	t.Run("writes into dir when given, not the journal's tree", func(t *testing.T) {
		cwd, worktree := t.TempDir(), t.TempDir()
		j := fixedJournal(t, cwd, nil)
		if err := j.RecordBlocked("T1", "t", "r", "", worktree); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(worktree, "BLOCKED.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(cwd, "BLOCKED.md")); err == nil {
			t.Fatal("BLOCKED.md written to cwd")
		}
	})
}

func TestAppendBlocked(t *testing.T) {
	t.Run("adds no heading to an existing BLOCKED.md, and redacts", func(t *testing.T) {
		cwd := t.TempDir()
		path := filepath.Join(cwd, "BLOCKED.md")
		if err := os.WriteFile(path, []byte("worker entry\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		j := fixedJournal(t, cwd, state.NewRedactor(nil, []string{"API_TOKEN=abcdefgh12345678"}))
		if err := j.AppendBlocked("replan: abcdefgh12345678\n", ""); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, path); got != "worker entry\nreplan: [redacted:API_TOKEN]\n" {
			t.Fatalf("BLOCKED.md = %q", got)
		}
	})

	t.Run("writes the heading when BLOCKED.md does not exist", func(t *testing.T) {
		cwd := t.TempDir()
		j := fixedJournal(t, cwd, nil)
		if err := j.AppendBlocked("x\n", cwd); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, filepath.Join(cwd, "BLOCKED.md")); got != blockedHeading+"x\n" {
			t.Fatalf("BLOCKED.md = %q", got)
		}
	})

	// Review finding 20261208-214933 T6: the existence check and the append
	// ran outside j.mu, so two goroutines blocking tasks on a tree with no
	// BLOCKED.md could both write the heading.
	t.Run("writes the heading once when goroutines block tasks at the same time", func(t *testing.T) {
		const writers = 8
		for round := 0; round < 200; round++ {
			cwd := t.TempDir()
			j := fixedJournal(t, cwd, nil)
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make(chan error, writers)
			for w := 0; w < writers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs <- j.RecordBlocked("T1", "t", "r", "", "")
				}()
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			if n := strings.Count(readText(t, filepath.Join(cwd, "BLOCKED.md")), blockedHeading); n != 1 {
				t.Fatalf("round %d: %d headings", round, n)
			}
		}
	})

	t.Run("refuses a BLOCKED.md that is a directory", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.Mkdir(filepath.Join(cwd, "BLOCKED.md"), 0o777); err != nil {
			t.Fatal(err)
		}
		j := fixedJournal(t, cwd, nil)
		if err := j.AppendBlocked("x\n", ""); err == nil {
			t.Fatal("no error")
		}
	})
}
