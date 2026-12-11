package journal

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
)

// recorder is a journal under a temporary directory with the streamed events
// it delivered, as tests/journal-redact.test.ts's journalWith builds it.
type recorder struct {
	journal  *Journal
	streamed []map[string]any
}

func (r *recorder) disk(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(r.journal.Path())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// journalWith opens a journal with only the given patterns and no
// environment secrets, as `kalfa auto --jsonl` builds it.
func journalWith(t *testing.T, runID string, patterns []string) *recorder {
	t.Helper()
	return journalWithRedactor(t, runID, state.NewRedactor(patterns, nil))
}

func journalWithRedactor(t *testing.T, runID string, redactor EventRedactor) *recorder {
	t.Helper()
	r := &recorder{}
	j, err := New(t.TempDir(), runID, ".kalfa", state.NewRedactor(nil, nil), func(e map[string]any) {
		r.streamed = append(r.streamed, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	j.redactor = redactor
	r.journal = j
	return r
}

// lookaheadRedactor stands in for a JavaScript redact pattern with a
// lookahead, which the Go Redactor skips (ADR 0187). Each rule's regexp
// matches the pattern together with its lookahead, and only the capture
// group `keep` is replaced. Rules run in order, as the Redactor's patterns
// do; coverage is reported over the original text in UTF-16 code units.
// It is a test double for patterns that do not chain through placeholders.
type lookaheadRedactor []struct {
	re   *regexp.Regexp
	keep int
}

func (l lookaheadRedactor) apply(text string) string {
	for _, rule := range l {
		var b strings.Builder
		cursor := 0
		for _, m := range rule.re.FindAllStringSubmatchIndex(text, -1) {
			start, end := m[2*rule.keep], m[2*rule.keep+1]
			b.WriteString(text[cursor:start])
			b.WriteString(redacted)
			cursor = end
		}
		b.WriteString(text[cursor:])
		text = b.String()
	}
	return text
}

func (l lookaheadRedactor) Redact(text string) state.RedactionResult {
	out := l.apply(text)
	return state.RedactionResult{Text: out, Redacted: out != text}
}

func (l lookaheadRedactor) RedactWithCoverage(text string) state.CoverageResult {
	covered := [][2]int{}
	for _, rule := range l {
		for _, m := range rule.re.FindAllStringSubmatchIndex(text, -1) {
			start, end := m[2*rule.keep], m[2*rule.keep+1]
			covered = append(covered, [2]int{jsstr.Len(text[:start]), jsstr.Len(text[:end])})
		}
	}
	return state.CoverageResult{RedactionResult: l.Redact(text), Covered: covered}
}

func rule(pattern string, keep int) struct {
	re   *regexp.Regexp
	keep int
} {
	return struct {
		re   *regexp.Regexp
		keep int
	}{regexp.MustCompile(pattern), keep}
}

// onlyLine is the single line on disk, decoded, and checks that it equals
// the streamed event and that nothing in either contains any of hidden.
func onlyLine(t *testing.T, r *recorder, hidden ...string) map[string]any {
	t.Helper()
	text := r.disk(t)
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 1 || len(r.streamed) != 1 {
		t.Fatalf("want one line and one streamed event, got %q and %v", text, r.streamed)
	}
	streamed, _ := json.Marshal(r.streamed)
	for _, h := range hidden {
		if strings.Contains(text, h) {
			t.Errorf("disk line contains %q: %s", h, text)
		}
		if strings.Contains(string(streamed), h) {
			t.Errorf("streamed event contains %q: %s", h, streamed)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &parsed); err != nil {
		t.Fatalf("line does not parse: %v: %s", err, lines[0])
	}
	if !reflect.DeepEqual(parsed, r.streamed[0]) {
		t.Errorf("disk %v != streamed %v", parsed, r.streamed[0])
	}
	return r.streamed[0]
}

// matchObject is expect(got).toMatchObject(want) for decoded JSON.
func matchObject(t *testing.T, got, want map[string]any) {
	t.Helper()
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("missing %q in %v", k, got)
			continue
		}
		if wm, ok := w.(map[string]any); ok {
			gm, ok := g.(map[string]any)
			if !ok {
				t.Errorf("%q = %v, want an object", k, g)
				continue
			}
			matchObject(t, gm, wm)
			continue
		}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%q = %#v, want %#v", k, g, w)
		}
	}
}

func TestF16RedactionKeepsWhatTheWholeLinePassCovered(t *testing.T) {
	t.Run("keeps a run id masked when a field-aware pattern forces the envelope fallback", func(t *testing.T) {
		r := journalWith(t, "secret-run-7", []string{`"runId":"[^"]+"`})
		if err := r.journal.Event("auto_start", Field{"chainId", "c1"}); err != nil {
			t.Fatal(err)
		}
		got := onlyLine(t, r, "secret-run-7")
		matchObject(t, got, map[string]any{"type": "auto_start", "runId": "[redacted]"})
	})

	t.Run("keeps a field covered by a cross-field match masked when a finer rule changes its neighbour", func(t *testing.T) {
		r := journalWith(t, "r1", []string{`"costUsd":0\.01,"finalBranch":"[^"]*"`, `"costUsd":0\.01`})
		err := r.journal.Event("auto_end",
			Field{"chainId", "c1"}, Field{"reason", "converged"}, Field{"costUsd", 0.01}, Field{"finalBranch", "kalfa/private-branch"})
		if err != nil {
			t.Fatal(err)
		}
		got := onlyLine(t, r, "private-branch")
		matchObject(t, got, map[string]any{
			"type": "auto_end", "reason": "converged", "costUsd": "[redacted]", "finalBranch": "[redacted]",
		})
	})
}

func TestF26TheFallbackKeepsWhatTheWholeLinePassDidToKeys(t *testing.T) {
	// The first two cases' key rules are lookaheads, which the Go Redactor
	// does not run (ADR 0187); lookaheadRedactor applies them as V8 would.
	settings := json.RawMessage(`{"privateKey":123}`)

	t.Run("keeps a key redacted when its rule matches only in the context of the original value", func(t *testing.T) {
		// privateKey(?=":123) and "chainId":"c1"
		r := journalWithRedactor(t, "r1", lookaheadRedactor{rule(`(privateKey)":123`, 1), rule(`"chainId":"c1"`, 0)})
		if err := r.journal.Event("auto_start", Field{"chainId", "c1"}, Field{"settings", settings}); err != nil {
			t.Fatal(err)
		}
		got := onlyLine(t, r, "privateKey")
		matchObject(t, got, map[string]any{
			"type": "auto_start", "chainId": "[redacted]", "settings": map[string]any{"[redacted]": float64(123)},
		})
	})

	t.Run("keeps a key redacted when its contextual match consumes the colon but not the value", func(t *testing.T) {
		// "privateKey":(?=123) and "chainId":"c1"
		r := journalWithRedactor(t, "r1", lookaheadRedactor{rule(`("privateKey":)123`, 1), rule(`"chainId":"c1"`, 0)})
		if err := r.journal.Event("auto_start", Field{"chainId", "c1"}, Field{"settings", settings}); err != nil {
			t.Fatal(err)
		}
		got := onlyLine(t, r, "privateKey")
		matchObject(t, got, map[string]any{
			"type": "auto_start", "chainId": "[redacted]", "settings": map[string]any{"[redacted]": float64(123)},
		})
	})

	t.Run("keeps an untouched nested __proto__ property when an unrelated field forces the fallback", func(t *testing.T) {
		r := journalWith(t, "r1", []string{`"chainId":"c1"`})
		err := r.journal.Event("auto_start",
			Field{"chainId", "c1"}, Field{"settings", json.RawMessage(`{"__proto__":{"polluted":true},"max_rounds":6}`)})
		if err != nil {
			t.Fatal(err)
		}
		if text := r.disk(t); !strings.Contains(text, `"settings":{"__proto__":{"polluted":true},"max_rounds":6}`) {
			t.Fatalf("settings not kept: %s", text)
		}
		got := onlyLine(t, r)
		s, _ := got["settings"].(map[string]any)
		if _, ok := s["__proto__"]; !ok {
			t.Errorf("__proto__ is not an own property of %v", s)
		}
		matchObject(t, got, map[string]any{"chainId": "[redacted]"})
	})
}

func TestRedactEvent(t *testing.T) {
	t.Run("a line the whole-line pass leaves valid is returned byte for byte", func(t *testing.T) {
		in := `{"a":"sk-abcdefghijklmnopqrstuvwxyz","b":1}`
		got := RedactEvent(in, state.NewRedactor(nil, nil))
		if got != `{"a":"[redacted]","b":1}` {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("masks by UTF-16 offsets past characters outside the BMP", func(t *testing.T) {
		// Byte offsets would land the coverage of "chainId":"c1" on a
		// neighbour; UTF-16 offsets land it on chainId alone.
		in := `{"note":"😀😀😀é","chainId":"c1","other":"keep"}`
		got := RedactEvent(in, state.NewRedactor([]string{`"chainId":"c1"`}, nil))
		if got != `{"note":"😀😀😀é","chainId":"[redacted]","other":"keep"}` {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("masks every value when re-serializing does not reproduce the line", func(t *testing.T) {
		in := `{"a": "x", "b":"y"}`
		got := RedactEvent(in, state.NewRedactor([]string{`"b":"y"`}, nil))
		if got != `{"a":"[redacted]","b":"[redacted]"}` {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("integer-like keys keep JavaScript order through the fallback", func(t *testing.T) {
		in := `{"2":"a","10":"b","x":"c1"}`
		got := RedactEvent(in, state.NewRedactor([]string{`"x":"c1"`}, nil))
		if got != `{"2":"a","10":"b","x":"[redacted]"}` {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("a line that is not JSON becomes the bare envelope", func(t *testing.T) {
		got := RedactEvent(`not json sk-abcdefghijklmnopqrstuvwxyz`, state.NewRedactor(nil, nil))
		if got != `{"redacted":"event"}` {
			t.Fatalf("got %s", got)
		}
	})
}

// Every want below was printed by node for redactEvent(JSON.parse(in), new
// Redactor(patterns, {})) from the built src/journal/journal.ts.
func TestRedactEventMatchesTypeScript(t *testing.T) {
	cases := []struct {
		name     string
		patterns []string
		in, want string
	}{
		{"every key collides into [redacted] and the event falls back to the envelope", []string{`"[^"]*":`},
			`{"at":"x","runId":"r","type":"t","a":1,"b":{"c":2}}`,
			`{"redacted":"event"}`},
		{"a match across array items masks each item", []string{`1,2`},
			`{"at":"x","runId":"r","type":"t","list":[1,2,3],"other":"k"}`,
			`{"at":"x","runId":"r","type":"t","list":["[redacted]","[redacted]",3],"other":"k"}`},
		{"a match eating a closing quote masks the string", []string{`abc"`},
			`{"at":"x","runId":"r","type":"t","s":"xxabc","n":5}`,
			`{"at":"x","runId":"r","type":"t","s":"[redacted]","n":5}`},
		{"a built-in match then a field rule", []string{`"token":"[redacted]"`},
			`{"at":"x","runId":"r","type":"t","token":"sk-abcdefghijklmnopqrstuv","z":1}`,
			`{"at":"x","runId":"r","type":"t","token":"[redacted]","z":1}`},
		{"a rule that matches only in pair context", []string{`{"k":`, `"chainId":"c1"`},
			`{"at":"x","runId":"r","type":"t","chainId":"c1","nest":{"k":"v","m":1}}`,
			`{"at":"x","runId":"r","type":"t","chainId":"[redacted]","nest":{"[redacted]":"v","m":1}}`},
		{"a colon-only rule renames the key and leaves the value (ADR 0109)", []string{`"privateKey":`, `"chainId":"c1"`},
			`{"at":"x","runId":"r","type":"t","chainId":"c1","settings":{"privateKey":123}}`,
			`{"at":"x","runId":"r","type":"t","chainId":"[redacted]","settings":{"[redacted]":123}}`},
		{"a match across two envelope fields", []string{`"type":"t","taskId"`},
			`{"at":"x","runId":"r","type":"t","taskId":"T1","attempt":2,"phase":"gate"}`,
			`{"at":"x","runId":"r","type":"[redacted]","[redacted]":"T1","attempt":2,"phase":"gate"}`},
		{"characters outside the BMP before the matched field", []string{`"chainId":"c1"`},
			`{"at":"x","runId":"r","type":"t","n":"😀é","chainId":"c1","o":"k"}`,
			`{"at":"x","runId":"r","type":"t","n":"😀é","chainId":"[redacted]","o":"k"}`},
		{"a match inside a key's text", []string{`rivate`, `"chainId":"c1"`},
			`{"at":"x","runId":"r","type":"t","chainId":"c1","privateKey":{"a":1}}`,
			`{"at":"x","runId":"r","type":"t","chainId":"[redacted]","[redacted]":{"a":1}}`},
		{"a match from a closing brace into the next key", []string{`},"z"`},
			`{"at":"x","runId":"r","type":"t","o":{"a":1},"z":2}`,
			`{"at":"x","runId":"r","type":"t","o":{"a":1},"[redacted]":2}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RedactEvent(c.in, state.NewRedactor(c.patterns, nil)); got != c.want {
				t.Fatalf("RedactEvent = %s, want %s", got, c.want)
			}
		})
	}
}
