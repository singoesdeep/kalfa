package config

import (
	"os"
	"path/filepath"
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
