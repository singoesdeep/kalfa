package plan

import (
	"strconv"
	"strings"
)

// Waves and FormatWaves port waves and formatWaves from src/runner/lanes.ts.
// They live here, not in internal/runner, because `kalfa validate` prints
// them and internal/config must not depend on the runner. internal/runner
// (G3) must use these rather than define its own copies.

// Waves returns the plan in waves: wave 1 has no dependencies, wave n
// depends only on earlier waves. It is how much the plan allows to run at
// once — the real schedule is greedy, starting a task the moment its
// dependencies land.
func Waves(plan Plan) [][]string {
	ordered := TopoOrder(plan)
	level := map[string]int{}
	for _, task := range ordered {
		n := 0
		for i, dep := range task.Deps {
			l := level[dep] + 1
			if i == 0 || l > n {
				n = l
			}
		}
		level[task.ID] = n
	}
	var out [][]string
	for _, task := range ordered {
		n := level[task.ID]
		for len(out) <= n {
			out = append(out, nil)
		}
		out[n] = append(out[n], task.ID)
	}
	return out
}

// FormatWaves returns the lines `validate` and `run --dry-run` print for a
// plan's waves. The TypeScript indent defaults to two spaces.
func FormatWaves(plan Plan, parallel int, indent string) []string {
	list := Waves(plan)
	widest := 0
	for _, w := range list {
		widest = max(widest, len(w))
	}
	var head string
	switch {
	case parallel > 1:
		head = "parallel schedule (policy.parallel: " + strconv.Itoa(parallel) + ") — up to " +
			strconv.Itoa(min(parallel, widest)) + " at once:"
	case widest > 1:
		head = "parallel schedule — policy.parallel is 1, so these run one at a time; up to " +
			strconv.Itoa(widest) + " could run at once:"
	default:
		head = "parallel schedule — every task depends on the one before; nothing could run at once:"
	}
	lines := []string{head}
	for i, wave := range list {
		lines = append(lines, indent+"wave "+strconv.Itoa(i+1)+": "+strings.Join(wave, ", "))
	}
	return lines
}
