package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const minimalConfig = "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"

func writeFile(t *testing.T, dir, name, text string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// tempDir is t.TempDir made absolute and clean, as the loader reports paths.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// configError checks err is a *ConfigError about path and returns its message.
func configError(t *testing.T, err error, path string) string {
	t.Helper()
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("want *ConfigError, got %T %v", err, err)
	}
	if ce.Path != path {
		t.Fatalf("path: got %q, want %q", ce.Path, path)
	}
	if ce.Error() != ce.Message {
		t.Fatalf("Error() %q differs from Message %q", ce.Error(), ce.Message)
	}
	return ce.Message
}

func mustLoadConfig(t *testing.T, cwd, explicit string) Config {
	t.Helper()
	c, _, err := LoadConfig(cwd, explicit)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestLoadConfigFromTests ports the loadConfig cases of tests/gc.test.ts,
// tests/auto.test.ts and tests/followup.test.ts that test loading itself.
func TestLoadConfigFromTests(t *testing.T) {
	t.Run("is optional: the repository kalfa.yaml and a config without it load, and absent means no auto collection", func(t *testing.T) {
		own := mustLoadConfig(t, filepath.Join("..", ".."), "")
		if own.Isolation.GC != nil && own.Isolation.GC.Auto {
			t.Fatalf("repository gc.auto is true")
		}

		repo := tempDir(t)
		writeFile(t, repo, "kalfa.yaml", minimalConfig)
		loaded := mustLoadConfig(t, repo, "")
		if loaded.Isolation.GC != nil {
			t.Fatalf("gc: got %+v, want absent", loaded.Isolation.GC)
		}
		if want := mustParse(t, decodeYAML(t, minimalConfig)); !reflect.DeepEqual(loaded, want) {
			t.Fatalf("loaded config differs from Parse:\n%s\n%s", marshal(t, loaded), marshal(t, want))
		}
	})

	t.Run("keeps the previous configuration when kalfa.yaml no longer loads, says so and journals it", func(t *testing.T) {
		// Only the loading part: an unparseable kalfa.yaml is a ConfigError
		// that says it is not valid YAML.
		cwd := tempDir(t)
		path := writeFile(t, cwd, "kalfa.yaml", "agents: [\n")
		_, _, err := LoadConfig(cwd, "kalfa.yaml")
		if msg := configError(t, err, path); !strings.Contains(msg, "is not valid YAML") {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("loads the documented defaults from a config without autopilot", func(t *testing.T) {
		cwd := tempDir(t)
		writeFile(t, cwd, "kalfa.yaml", minimalConfig)
		c := mustLoadConfig(t, cwd, "")
		if c.Policy.OnReviewChurn != "block" {
			t.Fatalf("on_review_churn: %q", c.Policy.OnReviewChurn)
		}
		if got := marshal(t, c.Autopilot); got != `{"fix_severity":"major","max_rounds":6,"stall_rounds":2,"max_cost_usd":null}` {
			t.Fatalf("autopilot: %s", got)
		}
	})

	t.Run("defaults an existing config to 6 and rejects values below one or fractional values", func(t *testing.T) {
		dir := tempDir(t)
		path := writeFile(t, dir, "kalfa.yaml", minimalConfig)
		if got := mustLoadConfig(t, dir, "").Policy.FollowupMaxFindingsPerTask; got != 6 {
			t.Fatalf("got %d", got)
		}
		for _, value := range []string{"0", "1.5"} {
			writeFile(t, dir, "kalfa.yaml", minimalConfig+"  followup_max_findings_per_task: "+value+"\n")
			_, _, err := LoadConfig(dir, "")
			if msg := configError(t, err, path); !strings.Contains(msg, "policy.followup_max_findings_per_task") {
				t.Fatalf("%s: got %q", value, msg)
			}
		}
	})
}

// TestLoadConfigTemplates ports the loading part of the cases in
// tests/reviewer-setup.test.ts. The templates move to Go with `kalfa init`
// (ADR 0155), so testdata/kalfa.codex.yaml and kalfa.claude.yaml hold the
// text exampleConfig({codexAvailable}) writes today.
func TestLoadConfigTemplates(t *testing.T) {
	load := func(t *testing.T, fixture string) Config {
		t.Helper()
		text, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		cwd := tempDir(t)
		writeFile(t, cwd, "kalfa.yaml", string(text))
		return mustLoadConfig(t, cwd, "")
	}

	t.Run("writes a codex reviewer when codex is available", func(t *testing.T) {
		c := load(t, "kalfa.codex.yaml")
		if c.Agents.Reviewer == nil || c.Agents.Reviewer.Provider != "codex" {
			t.Fatalf("reviewer: %+v", c.Agents.Reviewer)
		}
	})

	t.Run("writes a stronger, read-only claude reviewer when it is not", func(t *testing.T) {
		c := load(t, "kalfa.claude.yaml")
		r := c.Agents.Reviewer
		if r == nil || r.Provider != "claude" {
			t.Fatalf("reviewer: %+v", r)
		}
		if c.Agents.Builder.Model == nil || *c.Agents.Builder.Model != "sonnet" {
			t.Fatalf("builder model: %v", c.Agents.Builder.Model)
		}
		if r.Model == nil || *r.Model != "opus" {
			t.Fatalf("reviewer model: %v", r.Model)
		}
		if got := marshal(t, r); !strings.Contains(got, `"permission_mode":"dontAsk"`) ||
			!strings.Contains(got, `"disallowed_tools":["Edit","Write","MultiEdit","NotebookEdit"]`) ||
			!strings.Contains(got, `"Bash(git diff:*)"`) ||
			!strings.Contains(got, `"tools":["Read","Grep","Glob","Bash"]`) ||
			!strings.Contains(got, `"strict_mcp_config":true`) {
			t.Fatalf("reviewer: %s", got)
		}
	})

	t.Run("produces templates the loader accepts, with the new policy fields", func(t *testing.T) {
		for _, fixture := range []string{"kalfa.codex.yaml", "kalfa.claude.yaml"} {
			c := load(t, fixture)
			if !slices.Contains(c.Policy.DenyCommands, "Bash(git push:*)") {
				t.Fatalf("%s: deny_commands %v", fixture, c.Policy.DenyCommands)
			}
			if got := marshal(t, c.Pricing); got != "{}" {
				t.Fatalf("%s: pricing %s", fixture, got)
			}
		}
	})
}

func TestLoadConfig(t *testing.T) {
	t.Run("a missing config names the path and kalfa init", func(t *testing.T) {
		cwd := tempDir(t)
		path := filepath.Join(cwd, "kalfa.yaml")
		_, got, err := LoadConfig(cwd, "")
		if got != path {
			t.Fatalf("path: %q", got)
		}
		want := "no config at " + path + " \u2014 run `kalfa init` to write a starter one"
		if msg := configError(t, err, path); msg != want {
			t.Fatalf("got  %q\nwant %q", msg, want)
		}
	})

	t.Run("kalfa.yml is found when kalfa.yaml is absent", func(t *testing.T) {
		cwd := tempDir(t)
		path := writeFile(t, cwd, "kalfa.yml", minimalConfig)
		if got := FindConfigPath(cwd, ""); got != path {
			t.Fatalf("got %q", got)
		}
		_, got, err := LoadConfig(cwd, "")
		if err != nil || got != path {
			t.Fatalf("got %q, %v", got, err)
		}
	})

	t.Run("kalfa.yaml wins over kalfa.yml", func(t *testing.T) {
		cwd := tempDir(t)
		writeFile(t, cwd, "kalfa.yml", minimalConfig)
		path := writeFile(t, cwd, "kalfa.yaml", minimalConfig)
		if got := FindConfigPath(cwd, ""); got != path {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("with neither present the path is kalfa.yaml", func(t *testing.T) {
		cwd := tempDir(t)
		if got := FindConfigPath(cwd, ""); got != filepath.Join(cwd, "kalfa.yaml") {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("an explicit relative path is resolved against cwd", func(t *testing.T) {
		cwd := tempDir(t)
		if err := os.Mkdir(filepath.Join(cwd, "conf"), 0o755); err != nil {
			t.Fatal(err)
		}
		path := writeFile(t, filepath.Join(cwd, "conf"), "other.yaml", minimalConfig)
		writeFile(t, cwd, "kalfa.yaml", "not: [valid\n")
		if got := FindConfigPath(cwd, filepath.Join("conf", "..", "conf", "other.yaml")); got != path {
			t.Fatalf("got %q", got)
		}
		_, got, err := LoadConfig(cwd, filepath.Join("conf", "other.yaml"))
		if err != nil || got != path {
			t.Fatalf("got %q, %v", got, err)
		}
	})

	t.Run("an explicit absolute path is kept", func(t *testing.T) {
		cwd, other := tempDir(t), tempDir(t)
		path := writeFile(t, other, "x.yaml", minimalConfig)
		if got := FindConfigPath(cwd, path); got != path {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("invalid YAML keeps the message prefix", func(t *testing.T) {
		cwd := tempDir(t)
		path := writeFile(t, cwd, "kalfa.yaml", "agents: [\n")
		_, _, err := LoadConfig(cwd, "")
		prefix := path + " is not valid YAML: "
		if msg := configError(t, err, path); !strings.HasPrefix(msg, prefix) || len(msg) == len(prefix) {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("a second YAML document is invalid YAML", func(t *testing.T) {
		cwd := tempDir(t)
		path := writeFile(t, cwd, "kalfa.yaml", minimalConfig+"---\nb: 2\n")
		_, _, err := LoadConfig(cwd, "")
		if msg := configError(t, err, path); !strings.HasPrefix(msg, path+" is not valid YAML: ") {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("a schema error is the FormatIssues text", func(t *testing.T) {
		cwd := tempDir(t)
		path := writeFile(t, cwd, "kalfa.yaml", "agents:\n  builder:\n    provider: nope\npolicy:\n  review: false\n  max_attempts: 0\n")
		_, _, err := LoadConfig(cwd, "")
		want := path + " is not valid:\n" +
			"  agents.builder.provider: Invalid enum value. Expected 'claude' | 'codex', received 'nope'\n" +
			"  policy.max_attempts: Number must be greater than or equal to 1"
		if msg := configError(t, err, path); msg != want {
			t.Fatalf("got  %q\nwant %q", msg, want)
		}
	})

	t.Run("an empty or comment-only file is a null root", func(t *testing.T) {
		for _, text := range []string{"", "# only a comment\n"} {
			cwd := tempDir(t)
			path := writeFile(t, cwd, "kalfa.yaml", text)
			_, _, err := LoadConfig(cwd, "")
			want := path + " is not valid:\n  (root): Expected object, received null"
			if msg := configError(t, err, path); msg != want {
				t.Fatalf("%q: got %q", text, msg)
			}
		}
	})

	t.Run("non-string YAML keys are stringified", func(t *testing.T) {
		cwd := tempDir(t)
		path := writeFile(t, cwd, "kalfa.yaml", minimalConfig+"pricing:\n  m:\n    input_per_mtok: 1\n    output_per_mtok: 2\n    3: x\n")
		_, _, err := LoadConfig(cwd, "")
		want := path + " is not valid:\n  pricing.m: Unrecognized key(s) in object: '3'"
		if msg := configError(t, err, path); msg != want {
			t.Fatalf("got  %q\nwant %q", msg, want)
		}
	})
}

const validPlanJSON = `{"version":1,"goal":"Build the seed","parentRunId":"r1","tasks":[{"id":"T1","title":"Build T1"},{"id":"T2","title":"Build T2","deps":["T1"],"review":false}]}`

const validPlanYAML = "version: 1\ngoal: Build the seed\ntasks:\n  - id: T1\n    title: Build T1\n  - id: T2\n    title: Build T2\n    deps: [T1]\n"

func TestLoadPlan(t *testing.T) {
	t.Run("a .json plan is parsed as JSON", func(t *testing.T) {
		dir := tempDir(t)
		path := writeFile(t, dir, "kalfa.plan.json", validPlanJSON)
		p, got, err := LoadPlan(dir, "kalfa.plan.json")
		if err != nil || got != path {
			t.Fatalf("got %q, %v", got, err)
		}
		if p.ParentRunID != "r1" || len(p.Tasks) != 2 || p.Tasks[1].Deps[0] != "T1" || *p.Tasks[1].Review {
			t.Fatalf("got %+v", p)
		}
	})

	t.Run("a .yaml plan is parsed as YAML", func(t *testing.T) {
		dir := tempDir(t)
		writeFile(t, dir, "plan.yaml", validPlanYAML)
		p, _, err := LoadPlan(dir, "plan.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if p.Version != 1 || p.Goal != "Build the seed" || len(p.Tasks) != 2 || p.Tasks[1].Deps[0] != "T1" {
			t.Fatalf("got %+v", p)
		}
	})

	t.Run("any path not ending in .json is parsed as YAML", func(t *testing.T) {
		dir := tempDir(t)
		writeFile(t, dir, "plan.txt", validPlanYAML)
		if _, _, err := LoadPlan(dir, "plan.txt"); err != nil {
			t.Fatal(err)
		}
		// YAML is a superset of this JSON, but YAML text is not JSON.
		path := writeFile(t, dir, "yaml.json", validPlanYAML)
		_, _, err := LoadPlan(dir, "yaml.json")
		if msg := configError(t, err, path); !strings.HasPrefix(msg, path+" could not be parsed: ") {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("a missing plan", func(t *testing.T) {
		dir := tempDir(t)
		path := filepath.Join(dir, "nope.yaml")
		_, _, err := LoadPlan(dir, "nope.yaml")
		if msg := configError(t, err, path); msg != "no plan at "+path {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("an empty JSON plan could not be parsed", func(t *testing.T) {
		dir := tempDir(t)
		path := writeFile(t, dir, "plan.json", "")
		_, _, err := LoadPlan(dir, "plan.json")
		prefix := path + " could not be parsed: "
		if msg := configError(t, err, path); !strings.HasPrefix(msg, prefix) || len(msg) == len(prefix) {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("invalid YAML could not be parsed", func(t *testing.T) {
		dir := tempDir(t)
		path := writeFile(t, dir, "plan.yaml", "tasks: [\n")
		_, _, err := LoadPlan(dir, "plan.yaml")
		if msg := configError(t, err, path); !strings.HasPrefix(msg, path+" could not be parsed: ") {
			t.Fatalf("got %q", msg)
		}
	})

	t.Run("a schema-invalid plan is the FormatIssues text", func(t *testing.T) {
		dir := tempDir(t)
		path := writeFile(t, dir, "bad.yaml", "version: 1\ngoal: g\ntasks: []\n")
		_, _, err := LoadPlan(dir, "bad.yaml")
		want := path + " is not valid:\n  tasks: Array must contain at least 1 element(s)"
		if msg := configError(t, err, path); msg != want {
			t.Fatalf("got  %q\nwant %q", msg, want)
		}
	})

	t.Run("date-like YAML scalars stay strings", func(t *testing.T) {
		dir := tempDir(t)
		writeFile(t, dir, "p.yaml", "version: 1\ngoal: 2001-12-14\ntasks:\n  - id: T1\n    title: 2001-12-14T10:00:00Z\n")
		p, _, err := LoadPlan(dir, "p.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if p.Goal != "2001-12-14" || p.Tasks[0].Title != "2001-12-14T10:00:00Z" {
			t.Fatalf("got %+v", p)
		}
	})

	t.Run("an empty YAML plan is a null root", func(t *testing.T) {
		dir := tempDir(t)
		path := writeFile(t, dir, "plan.yaml", "")
		_, _, err := LoadPlan(dir, "plan.yaml")
		want := path + " is not valid:\n  (root): Expected object, received null"
		if msg := configError(t, err, path); msg != want {
			t.Fatalf("got %q", msg)
		}
	})
}
