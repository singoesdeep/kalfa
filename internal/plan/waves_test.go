package plan

import (
	"reflect"
	"strings"
	"testing"
)

// Ported from tests/parallel.test.ts: only the cases that call waves and
// formatWaves directly. The rest of that file exercises the runner (G3).
func TestWaves(t *testing.T) {
	t.Run("computes waves from the dependency graph", func(t *testing.T) {
		plan, issues := ParsePlan(map[string]any{
			"version": float64(1),
			"goal":    "g",
			"tasks": []any{
				map[string]any{"id": "A", "title": "a"},
				map[string]any{"id": "B", "title": "b"},
				map[string]any{"id": "C", "title": "c", "deps": []any{"A"}},
				map[string]any{"id": "D", "title": "d", "deps": []any{"A", "C"}},
				map[string]any{"id": "E", "title": "e", "deps": []any{"B"}},
			},
		})
		if len(issues) > 0 {
			t.Fatalf("plan did not parse: %v", issues)
		}
		want := [][]string{{"A", "B"}, {"C", "E"}, {"D"}}
		if got := Waves(plan); !reflect.DeepEqual(got, want) {
			t.Fatalf("Waves = %v, want %v", got, want)
		}
		lines := FormatWaves(plan, 2, "  ")
		if !strings.Contains(lines[0], "policy.parallel: 2") {
			t.Errorf("lines[0] = %q, want it to contain %q", lines[0], "policy.parallel: 2")
		}
		if lines[1] != "  wave 1: A, B" {
			t.Errorf("lines[1] = %q, want %q", lines[1], "  wave 1: A, B")
		}
		if first := FormatWaves(plan, 1, "  ")[0]; !strings.Contains(first, "up to 2 could run at once") {
			t.Errorf("FormatWaves(plan, 1)[0] = %q, want it to contain %q", first, "up to 2 could run at once")
		}
	})
}
