package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
)

var parityDir = filepath.Join("..", "..", "testdata", "parity")

// parityPlaceholder replaces every absolute input path, as README "Paths" says.
const parityPlaceholder = "<PATH>"

// parityCaseDirs lists the case directories under testdata/parity/<kind>,
// sorted by name.
func parityCaseDirs(t *testing.T, kind string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(parityDir, kind))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatalf("no cases under %s", kind)
	}
	return names
}

// scrubPaths replaces each path, longest first, with <PATH>, as scrub in
// scripts/parity.mjs does.
func scrubPaths(text string, paths ...string) string {
	sorted := append([]string(nil), paths...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, p := range sorted {
		if p != "" {
			text = strings.ReplaceAll(text, p, parityPlaceholder)
		}
	}
	return text
}

// asJSONValue round-trips v through json.Marshal so it compares with a
// decoded golden.
func asJSONValue(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// readGoldenJSON decodes <caseDir>/expected.json.
func readGoldenJSON(t *testing.T, caseDir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(caseDir, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	return want
}

// absCaseDir is the case directory as an absolute path, the cwd the script
// and the CLI ran with.
func absCaseDir(t *testing.T, kind, name string) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(parityDir, kind, name))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// configErrorMessage is the message of a *ConfigError with its path replaced
// by <PATH>. Any other error fails the test, as the script rethrows it.
func configErrorMessage(t *testing.T, err error, path string) string {
	t.Helper()
	var cerr *ConfigError
	if !errors.As(err, &cerr) {
		t.Fatalf("error is %T, not *ConfigError: %v", err, err)
	}
	return scrubPaths(cerr.Message, cerr.Path, path)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestConfigParity(t *testing.T) {
	for _, name := range parityCaseDirs(t, "config") {
		t.Run(name, func(t *testing.T) {
			dir := absCaseDir(t, "config", name)
			want := readGoldenJSON(t, dir)

			cfg, path, err := LoadConfig(dir, "")
			if err == nil {
				got := asJSONValue(t, map[string]any{"ok": true, "config": cfg})
				if !reflect.DeepEqual(got, any(want)) {
					t.Fatalf("config mismatch\n got: %s\nwant: %s", mustJSON(t, got), mustJSON(t, want))
				}
				return
			}

			msg := configErrorMessage(t, err, path)
			if ok, _ := want["ok"].(bool); ok {
				t.Fatalf("LoadConfig failed, golden expects success: %s", msg)
			}
			if prefix, isPrefix := want["errorPrefix"].(string); isPrefix {
				if !strings.HasPrefix(msg, prefix) {
					t.Fatalf("error does not start with the golden prefix\n got: %q\nwant prefix: %q", msg, prefix)
				}
				return
			}
			wantMsg, hasError := want["error"].(string)
			if !hasError {
				t.Fatalf("golden has neither error nor errorPrefix: %s", mustJSON(t, want))
			}
			if msg != wantMsg {
				t.Fatalf("error mismatch\n got: %q\nwant: %q", msg, wantMsg)
			}
		})
	}
}

func TestPlanParity(t *testing.T) {
	for _, name := range parityCaseDirs(t, "plan") {
		t.Run(name, func(t *testing.T) {
			dir := absCaseDir(t, "plan", name)
			want := readGoldenJSON(t, dir)

			var result map[string]any
			p, path, err := LoadPlan(dir, "kalfa.plan.json")
			if err == nil {
				order := []string{}
				for _, task := range plan.TopoOrder(p) {
					order = append(order, task.ID)
				}
				// formatDepWarnings(plan) in the script takes the default indent.
				warnings := plan.FormatDepWarnings(p, "  ")
				if warnings == nil {
					warnings = []string{}
				}
				result = map[string]any{"ok": true, "plan": p, "order": order, "depWarnings": warnings}
			} else {
				result = map[string]any{"ok": false, "error": configErrorMessage(t, err, path)}
			}

			got := asJSONValue(t, result)
			if !reflect.DeepEqual(got, any(want)) {
				t.Fatalf("plan mismatch\n got: %s\nwant: %s", mustJSON(t, got), mustJSON(t, want))
			}
		})
	}
}

// validateStdout is what `kalfa validate -c kalfa.yaml -p kalfa.plan.json`
// writes to stdout with cwd as its working directory, once both files load.
// The action in src/cli/program.ts writes nothing besides the report.
func validateStdout(t *testing.T, cwd string) (string, []string) {
	t.Helper()
	cfg, cfgPath, err := LoadConfig(cwd, "kalfa.yaml")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	p, planPath, err := LoadPlan(cwd, "kalfa.plan.json")
	if err != nil {
		t.Fatalf("LoadPlan: %v", err)
	}
	return RenderValidate(cfg, cfgPath, p, planPath), []string{cfgPath, planPath}
}

func TestValidateParity(t *testing.T) {
	for _, name := range parityCaseDirs(t, "validate") {
		t.Run(name, func(t *testing.T) {
			dir := absCaseDir(t, "validate", name)
			want, err := os.ReadFile(filepath.Join(dir, "expected.txt"))
			if err != nil {
				t.Fatal(err)
			}

			out, paths := validateStdout(t, dir)
			got := scrubPaths(out, paths...)
			if got != string(want) {
				t.Fatalf("validate output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
			}
		})
	}
}
