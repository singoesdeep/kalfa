package gc

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// tests/gc.test.ts: the cases whose body calls runGc.

func strp(s string) *string { return &s }

func boolp(b bool) *bool { return &b }

// runCommand is RunCommand with NOW, no live process and the output joined.
func runCommand(t *testing.T, cwd string, opts CommandOptions) string {
	t.Helper()
	var out strings.Builder
	if err := RunCommand(cwd, opts, func(s string) { out.WriteString(s) }, Seams{Now: NOW, IsAlive: dead}); err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	return out.String()
}

func TestKalfaGcCommand(t *testing.T) {
	t.Run("the CLI lists each candidate run with the space it would free", func(t *testing.T) {
		f := newGcFixture(t)
		// The default worktree root, as `kalfa gc` uses it without a kalfa.yaml.
		f.wtRoot = filepath.Join(f.base, ".kalfa-worktrees", "my repo")
		mkdirAll(t, f.wtRoot)
		for n := 1; n <= 4; n++ {
			f.makeRun("20261101-00000"+string(rune('0'+n)), runOpts{finishedAt: day(float64(10 - n))})
		}
		text := runCommand(t, f.repo, CommandOptions{})
		if !regexp.MustCompile(`(?m)^run 20261101-000001 \(finished [^)]+\): would free \d+(\.\d)? (B|KB|MB)$`).MatchString(text) {
			t.Fatalf("no candidate line in:\n%s", text)
		}
		if strings.Contains(text, "run 20261101-000002") {
			t.Fatalf("lists run 2:\n%s", text)
		}
		if !regexp.MustCompile(`(?m)^in all: would free `).MatchString(text) {
			t.Fatalf("no total in:\n%s", text)
		}
		if !strings.HasSuffix(strings.TrimRight(text, " \t\r\n"), "nothing deleted; pass --yes to remove") {
			t.Fatalf("does not end with the dry-run line:\n%s", text)
		}
		if !existsPath(filepath.Join(f.wtRoot, "20261101-000001")) {
			t.Fatal("the dry run removed run 1")
		}

		var plan GcPlan
		if err := json.Unmarshal([]byte(runCommand(t, f.repo, CommandOptions{JSON: true})), &plan); err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, c := range plan.Candidates {
			ids = append(ids, c.RunID)
		}
		equal(t, "json candidates", ids, []string{"20261101-000001"})
		if !existsPath(filepath.Join(f.wtRoot, "20261101-000001")) {
			t.Fatal("the JSON dry run removed run 1")
		}

		removed := runCommand(t, f.repo, CommandOptions{Yes: true, Keep: strp("2")})
		if !regexp.MustCompile(`20261101-000002 {2}worktree {2}.+ {2}removed`).MatchString(removed) {
			t.Fatalf("no removal line in:\n%s", removed)
		}
		if existsPath(filepath.Join(f.wtRoot, "20261101-000001")) {
			t.Fatal("run 1 stayed")
		}
		if existsPath(filepath.Join(f.wtRoot, "20261101-000002")) {
			t.Fatal("run 2 stayed")
		}
		if !existsPath(filepath.Join(f.wtRoot, "20261101-000003")) {
			t.Fatal("run 3 was removed")
		}
	})
}

func TestIsolationGcCommand(t *testing.T) {
	const minimal = "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"

	t.Run("supplies the defaults of kalfa gc, and command-line flags win over it", func(t *testing.T) {
		f := newGcFixture(t)
		f.makeRun("20261101-000001", runOpts{finishedAt: day(30), artifacts: true})
		f.makeRun("20261101-000002", runOpts{finishedAt: day(20), artifacts: true})
		f.makeRun("20261101-000003", runOpts{finishedAt: day(5), artifacts: true})
		f.makeRun("20261101-000004", runOpts{finishedAt: day(1), artifacts: true})
		writeFile(t, filepath.Join(f.repo, "kalfa.yaml"),
			minimal+"isolation:\n  dir: ../wt\n  gc:\n    keep: 1\n    older_than_days: 10\n    artifacts: true\n")
		plan := func(opts CommandOptions) GcPlan {
			t.Helper()
			opts.JSON = true
			var p GcPlan
			if err := json.Unmarshal([]byte(runCommand(t, f.repo, opts)), &p); err != nil {
				t.Fatal(err)
			}
			return p
		}
		kinds := func(p GcPlan) []string {
			seen := map[string]bool{}
			out := []string{}
			for _, c := range p.Candidates {
				for _, x := range c.Paths {
					if !seen[string(x.Kind)] {
						seen[string(x.Kind)] = true
						out = append(out, string(x.Kind))
					}
				}
			}
			sort.Strings(out)
			return out
		}

		// From the config: keep 1, older than 10 days, with artifacts.
		fromConfig := plan(CommandOptions{})
		equal(t, "from config", candidateIDs(fromConfig), []string{"20261101-000001", "20261101-000002"})
		equal(t, "from config kinds", kinds(fromConfig), []string{"artifacts", "worktree"})

		// Each flag overrides its key.
		equal(t, "--keep 3", candidateIDs(plan(CommandOptions{Keep: strp("3")})), []string{"20261101-000001"})
		equal(t, "--older-than 25", candidateIDs(plan(CommandOptions{OlderThan: strp("25")})), []string{"20261101-000001"})
		equal(t, "--older-than 0", candidateIDs(plan(CommandOptions{OlderThan: strp("0")})), []string{"20261101-000001", "20261101-000002", "20261101-000003"})
		equal(t, "--no-artifacts kinds", kinds(plan(CommandOptions{Artifacts: boolp(false)})), []string{"worktree"})

		// Without isolation.gc the built-in defaults hold: keep 3, no age limit, no artifacts.
		writeFile(t, filepath.Join(f.repo, "kalfa.yaml"), minimal+"isolation:\n  dir: ../wt\n")
		builtIn := plan(CommandOptions{})
		equal(t, "built-in", candidateIDs(builtIn), []string{"20261101-000001"})
		equal(t, "built-in kinds", kinds(builtIn), []string{"worktree"})
	})
}

// Not in tests/gc.test.ts: the flag errors and a kalfa.yaml that fails to
// load, which the TypeScript suite leaves to the CLI.
func TestRunCommandErrors(t *testing.T) {
	f := newGcFixture(t)
	run := func(opts CommandOptions) (string, error) {
		var out strings.Builder
		err := RunCommand(f.repo, opts, func(s string) { out.WriteString(s) }, Seams{Now: NOW, IsAlive: dead})
		return out.String(), err
	}
	for _, c := range []struct {
		name string
		opts CommandOptions
		want string
	}{
		{"keep x", CommandOptions{Keep: strp("x")}, "--keep x: must be a whole number, 0 or more"},
		{"keep -1", CommandOptions{Keep: strp("-1")}, "--keep -1: must be a whole number, 0 or more"},
		{"keep 1.5", CommandOptions{Keep: strp("1.5")}, "--keep 1.5: must be a whole number, 0 or more"},
		{"older-than empty", CommandOptions{OlderThan: strp(" ")}, "--older-than  : must be a number of days, 0 or more"},
		{"older-than -1", CommandOptions{OlderThan: strp("-1")}, "--older-than -1: must be a number of days, 0 or more"},
		{"older-than abc", CommandOptions{OlderThan: strp("abc")}, "--older-than abc: must be a number of days, 0 or more"},
		{"older-than Infinity", CommandOptions{OlderThan: strp("Infinity")}, "--older-than Infinity: must be a number of days, 0 or more"},
	} {
		out, err := run(c.opts)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
		if out != "" {
			t.Errorf("%s: wrote %q", c.name, out)
		}
	}

	// Numbers JavaScript's Number() reads as days are accepted.
	for _, v := range []string{"0", " 2.5 ", "0x10", "1e1"} {
		if _, err := run(CommandOptions{OlderThan: strp(v)}); err != nil {
			t.Errorf("--older-than %q: %v", v, err)
		}
	}

	// An all-digit --keep too large for an int is accepted (ADR 0229).
	if _, err := run(CommandOptions{Keep: strp("99999999999999999999")}); err != nil {
		t.Errorf("--keep 99999999999999999999: %v", err)
	}

	// A dry run with nothing to collect, then a removal with nothing to remove.
	out, err := run(CommandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "empty dry run", out, "no finished run to collect\nnothing deleted; pass --yes to remove\n")
	out, err = run(CommandOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "empty removal", out, "nothing to remove\n")
	out, err = run(CommandOptions{Yes: true, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "empty removal JSON", out, "[]\n")

	// A kalfa.yaml that does not load fails the command.
	writeFile(t, filepath.Join(f.repo, "kalfa.yaml"), "agents: [\n")
	if _, err := run(CommandOptions{Keep: strp("x")}); err == nil || !strings.Contains(err.Error(), "is not valid YAML: ") {
		t.Fatalf("err = %v, want the config error first", err)
	}
}
