package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The starter templates equal the TypeScript's, byte for byte
// (testdata/parity/init, written by `npm run parity`).
func TestInitTemplatesParity(t *testing.T) {
	for _, tc := range []struct {
		file string
		got  string
	}{
		{"config-codex.yaml", ExampleConfigFor(true)},
		{"config-no-codex.yaml", ExampleConfigFor(false)},
		{"config-codex.yaml", ExampleConfig},
		{"plan.json", ExamplePlan},
		{"SKILL.md", AgentSkill},
	} {
		want, err := os.ReadFile(filepath.Join(parityDir, "init", tc.file))
		if err != nil {
			t.Fatal(err)
		}
		if tc.got != string(want) {
			t.Errorf("%s differs from the TypeScript golden", tc.file)
		}
	}
}

func TestStarterConfigWith(t *testing.T) {
	// The text it replaces must be there exactly once.
	for _, line := range []string{parallelPlaceholder, SetupPlaceholder} {
		if n := strings.Count(configTail, line); n != 1 {
			t.Errorf("%q is in the starter's tail %d times, want once", line, n)
		}
	}

	// The starter's own gates give the starter, but for the parallel line.
	for _, codex := range []bool{true, false} {
		want := strings.Replace(ExampleConfigFor(codex), "\n  # parallel: 2\n", "\n  parallel: 3\n", 1)
		if got := StarterConfigWith(codex, starterGates, 3, nil); got != want {
			t.Errorf("codex %v: the starter's gates do not give the starter:\n%s", codex, got)
		}
	}

	for _, tc := range []struct {
		name, gates string
		setup       []string
		wantGates   []string
		wantText    string
	}{
		{name: "empty", gates: "", wantText: "\ngates: []\n\npolicy:\n"},
		{name: "only comments", gates: "  # one\n\n  # two", wantText: "\ngates: []\n  # one\n\n  # two\n\npolicy:\n"},
		{name: "no newline at the end", gates: "  - name: a\n    run: b", wantGates: []string{"b"}, wantText: "    run: b\n\npolicy:\n"},
		{
			// Text in a gate that looks like what is replaced stays.
			name:      "placeholders in the gates",
			gates:     "  # parallel: 2\n  - name: a\n    run: b\n",
			setup:     []string{`npm ci "a: b" # \ é 😀`, "x\u0085y\u2028z\u007f\ufeff\n"},
			wantGates: []string{"b"},
			wantText:  "\ngates:\n  # parallel: 2\n  - name: a\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := StarterConfigWith(true, tc.gates, 2, tc.setup)
			if !strings.Contains(text, tc.wantText) {
				t.Errorf("%q is not in:\n%s", tc.wantText, text)
			}
			cfg := mustParse(t, decodeYAML(t, text))
			var runs []string
			for _, g := range cfg.Gates {
				runs = append(runs, g.Run)
			}
			if !reflect.DeepEqual(runs, tc.wantGates) {
				t.Errorf("gates %q, want %q", runs, tc.wantGates)
			}
			if cfg.Policy.Parallel != 2 {
				t.Errorf("parallel %d, want 2", cfg.Policy.Parallel)
			}
			if len(cfg.Isolation.Setup) != len(tc.setup) || len(tc.setup) > 0 && !reflect.DeepEqual(cfg.Isolation.Setup, tc.setup) {
				t.Errorf("setup %q, want %q", cfg.Isolation.Setup, tc.setup)
			}
		})
	}
}
