package plan

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// decode turns JSON text into the value ParsePlan takes, as JSON.parse would.
func decode(t *testing.T, text string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("bad test JSON: %v", err)
	}
	return v
}

func mustParse(t *testing.T, text string) Plan {
	t.Helper()
	plan, issues := ParsePlan(decode(t, text))
	if issues != nil {
		t.Fatalf("plan did not parse: %v", issues)
	}
	return plan
}

// issuesText is the stand-in for the TS tests' JSON.stringify(parsed): every
// message of a failed parse.
func issuesText(issues []validation.Issue) string {
	b, _ := json.Marshal(issues)
	return string(b)
}

func ids(tasks []Task) []string {
	out := make([]string, len(tasks))
	for i, t := range tasks {
		out[i] = t.ID
	}
	return out
}

// Ported from tests/plan.test.ts. TaskSchema is used in tests/contract.test.ts
// only to build a fixture task for the prompt; none of its cases test schema
// behaviour, so none are ported here.
func TestPlanSchema(t *testing.T) {
	t.Run("accepts a minimal plan", func(t *testing.T) {
		_, issues := ParsePlan(decode(t, `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"x"}]}`))
		if issues != nil {
			t.Fatalf("expected success, got %v", issues)
		}
	})

	t.Run("rejects duplicate ids", func(t *testing.T) {
		_, issues := ParsePlan(decode(t, `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"a"},{"id":"T1","title":"b"}]}`))
		if issues == nil {
			t.Fatal("expected failure")
		}
		if !strings.Contains(issuesText(issues), "duplicate task id") {
			t.Fatalf("got %v", issues)
		}
	})

	t.Run("rejects a dependency on an unknown task", func(t *testing.T) {
		_, issues := ParsePlan(decode(t, `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"a","deps":["T9"]}]}`))
		if issues == nil {
			t.Fatal("expected failure")
		}
		if !strings.Contains(issuesText(issues), "unknown task") {
			t.Fatalf("got %v", issues)
		}
	})

	t.Run("rejects a dependency cycle", func(t *testing.T) {
		_, issues := ParsePlan(decode(t, `{"version":1,"goal":"g","tasks":[{"id":"A","title":"a","deps":["B"]},{"id":"B","title":"b","deps":["A"]}]}`))
		if issues == nil {
			t.Fatal("expected failure")
		}
		if !strings.Contains(issuesText(issues), "cycle") {
			t.Fatalf("got %v", issues)
		}
	})

	t.Run("rejects unknown fields rather than silently ignoring them", func(t *testing.T) {
		_, issues := ParsePlan(decode(t, `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"a","dependsOn":["T0"]}]}`))
		if issues == nil {
			t.Fatal("expected failure")
		}
	})
}

func TestTopoOrder(t *testing.T) {
	t.Run("places every dependency before its dependent", func(t *testing.T) {
		plan := mustParse(t, `{"version":1,"goal":"g","tasks":[{"id":"C","title":"c","deps":["B"]},{"id":"A","title":"a"},{"id":"B","title":"b","deps":["A"]}]}`)
		order := ids(TopoOrder(plan))
		if !(slices.Index(order, "A") < slices.Index(order, "B")) {
			t.Fatalf("A not before B: %v", order)
		}
		if !(slices.Index(order, "B") < slices.Index(order, "C")) {
			t.Fatalf("B not before C: %v", order)
		}
	})

	t.Run("preserves author order among independent tasks", func(t *testing.T) {
		plan := mustParse(t, `{"version":1,"goal":"g","tasks":[{"id":"X","title":"x"},{"id":"Y","title":"y"},{"id":"Z","title":"z"}]}`)
		if got := ids(TopoOrder(plan)); !reflect.DeepEqual(got, []string{"X", "Y", "Z"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("emits each task exactly once when it is a shared dependency", func(t *testing.T) {
		plan := mustParse(t, `{"version":1,"goal":"g","tasks":[{"id":"A","title":"a"},{"id":"B","title":"b","deps":["A"]},{"id":"C","title":"c","deps":["A"]}]}`)
		if got := ids(TopoOrder(plan)); !reflect.DeepEqual(got, []string{"A", "B", "C"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// The cases below are not in the TypeScript tests. Their expectations were
// produced by running the same inputs through PlanSchema.safeParse with zod
// 3.25.76, and pin that ParsePlan reports every issue, in zod's order, with
// zod's messages and paths, and only runs the superRefine when zod would.
func TestParsePlanMatchesZod(t *testing.T) {
	type want struct{ path, message string }
	cases := []struct {
		name  string
		input string
		want  []want
	}{
		{"every issue on a dirty plan", `{"version":1,"goal":"","tasks":[{"id":"","title":""}],"x":1}`, []want{
			{"goal", "String must contain at least 1 character(s)"},
			{"tasks.0.id", "String must contain at least 1 character(s)"},
			{"tasks.0.id", "task id must be filename-safe (A-Z a-z 0-9 . _ -)"},
			{"tasks.0.title", "String must contain at least 1 character(s)"},
			{"", "Unrecognized key(s) in object: 'x'"},
		}},
		{"refines a dirty plan, with last-wins ids for the cycle", `{"version":1,"goal":"g","tasks":[{"id":"A","title":"","deps":["A","Z"]},{"id":"A","title":"b"}]}`, []want{
			{"tasks.0.title", "String must contain at least 1 character(s)"},
			{"", `duplicate task id "A"`},
			{"", `task "A" depends on itself`},
			{"", `task "A" depends on unknown task "Z"`},
		}},
		{"skips the refine after a bad version", `{"version":2,"goal":"g","tasks":[{"id":"A","title":"a","deps":["Z"]}]}`, []want{
			{"version", "Invalid literal value, expected 1"},
		}},
		{"skips the refine after a bad element type", `{"version":1,"goal":"g","tasks":[{"id":"A","title":"a","deps":["Z",3]}]}`, []want{
			{"tasks.0.deps.1", "Expected string, received number"},
		}},
		{"a missing version is an invalid literal", `{"goal":"g","tasks":[{"id":"a","title":"a"}]}`, []want{
			{"version", "Invalid literal value, expected 1"},
		}},
		{"a string version is an invalid literal", `{"version":"1","goal":"g","tasks":[{"id":"a","title":"a"}]}`, []want{
			{"version", "Invalid literal value, expected 1"},
		}},
		{"a root that is not an object", `"x"`, []want{{"", "Expected object, received string"}}},
		{"a null root", `null`, []want{{"", "Expected object, received null"}}},
		{"tasks that are not objects", `{"version":1,"goal":"g","tasks":["x",null]}`, []want{
			{"tasks.0", "Expected object, received string"},
			{"tasks.1", "Expected object, received null"},
		}},
		{"type errors in schema order, then unknown keys", `{"version":1,"goal":3,"tasks":[{"id":"a","title":"a","review":"x","deps":"q","b":1,"1":3}]}`, []want{
			{"goal", "Expected string, received number"},
			{"tasks.0.deps", "Expected array, received string"},
			{"tasks.0.review", "Expected boolean, received string"},
			{"tasks.0", "Unrecognized key(s) in object: '1', 'b'"},
		}},
		{"no tasks", `{"version":1,"goal":"g","tasks":[]}`, []want{{"tasks", "Array must contain at least 1 element(s)"}}},
		{"missing tasks", `{"version":1,"goal":"g"}`, []want{{"tasks", "Required"}}},
		{"a longer cycle names its path", `{"version":1,"goal":"g","tasks":[{"id":"A","title":"a","deps":["B"]},{"id":"B","title":"b","deps":["C"]},{"id":"C","title":"c","deps":["B"]}]}`, []want{
			{"", "dependency cycle: B -> C -> B"},
		}},
		{"an id that is not filename-safe", `{"version":1,"goal":"g","tasks":[{"id":"a b","title":"a"}]}`, []want{
			{"tasks.0.id", "task id must be filename-safe (A-Z a-z 0-9 . _ -)"},
		}},
		{"an empty parentRunId", `{"version":1,"goal":"g","parentRunId":"","tasks":[{"id":"a","title":"a"}]}`, []want{
			{"parentRunId", "String must contain at least 1 character(s)"},
		}},
		{"unknown root key, self dependency and its cycle", `{"version":1,"goal":"g","z":1,"tasks":[{"id":"a","title":"a","deps":["a"]}]}`, []want{
			{"", "Unrecognized key(s) in object: 'z'"},
			{"", `task "a" depends on itself`},
			{"", "dependency cycle: a -> a"},
		}},
		{"an unknown task key still refines", `{"version":1,"goal":"g","tasks":[{"id":"a","title":"a","deps":["q"],"extra":1}]}`, []want{
			{"tasks.0", "Unrecognized key(s) in object: 'extra'"},
			{"", `task "a" depends on unknown task "q"`},
		}},
		{"null gates", `{"version":1,"goal":"g","tasks":[{"id":"a","title":"a","gates":null}]}`, []want{
			{"tasks.0.gates", "Expected array, received null"},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, issues := ParsePlan(decode(t, c.input))
			got := make([]want, len(issues))
			for i, issue := range issues {
				got[i] = want{strings.Join(issue.Path, "."), issue.Message}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("issues\n got: %q\nwant: %q", got, c.want)
			}
		})
	}
}

func TestParsePlanMarshal(t *testing.T) {
	t.Run("keeps keys in schema order and present optional fields as given", func(t *testing.T) {
		plan := mustParse(t, `{"tasks":[{"review":false,"gates":[],"title":"t","id":"A"}],"goal":"g","version":1,"parentRunId":"p"}`)
		b, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"version":1,"goal":"g","parentRunId":"p","tasks":[{"id":"A","title":"t","details":"","deps":[],"files":[],"acceptance":[],"gates":[],"review":false}]}`
		if string(b) != want {
			t.Fatalf("\n got: %s\nwant: %s", b, want)
		}
	})

	t.Run("omits optional fields the input did not have", func(t *testing.T) {
		plan := mustParse(t, `{"version":1,"goal":"g","tasks":[{"id":"a","title":"a"}]}`)
		b, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"version":1,"goal":"g","tasks":[{"id":"a","title":"a","details":"","deps":[],"files":[],"acceptance":[]}]}`
		if string(b) != want {
			t.Fatalf("\n got: %s\nwant: %s", b, want)
		}
	})

	t.Run("accepts a version decoded as an integer, as yaml.v3 decodes it", func(t *testing.T) {
		raw := map[string]any{"version": 1, "goal": "g", "tasks": []any{map[string]any{"id": "a", "title": "a"}}}
		if _, issues := ParsePlan(raw); issues != nil {
			t.Fatalf("got %v", issues)
		}
	})
}
