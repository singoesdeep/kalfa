package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/process"
)

// The scenario setup below is the Go twin of scripts/e2e-parity.mjs: the same
// layout, environment and collection, so the only difference between a golden
// and what this test sees is the binary under test (ADR 0283).

const fixedDate = "2026-01-01T00:00:00Z"

type scenario struct {
	Files     map[string]string            `json:"files"`
	Git       *bool                        `json:"git"`
	Commit    bool                         `json:"commit"`
	Providers map[string][]json.RawMessage `json:"providers"`
	Steps     []struct {
		// Args nil makes the step setup between invocations, not recorded:
		// sleep SleepMs, write Write, then commit them as Commit.
		Args    []string          `json:"args"`
		Stdin   *string           `json:"stdin"`
		SleepMs int               `json:"sleepMs"`
		Write   map[string]string `json:"write"`
		Commit  *string           `json:"commit"`
	} `json:"steps"`
	Collect struct {
		Files    []string `json:"files"`
		Branches bool     `json:"branches"`
	} `json:"collect"`
}

type stepResult struct {
	Args     []string `json:"args"`
	Stdout   string   `json:"stdout"`
	Stderr   string   `json:"stderr"`
	ExitCode int      `json:"exitCode"`
}

type branch struct {
	Name     string   `json:"name"`
	Subjects []string `json:"subjects"`
}

type outcome struct {
	Steps         []stepResult      `json:"steps"`
	Files         map[string]string `json:"files"`
	Branches      []branch          `json:"branches"`
	ProviderCalls map[string]int    `json:"providerCalls"`
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func e2eDir(t *testing.T) string {
	return filepath.Join(moduleRoot(t), "testdata", "parity", "e2e")
}

// lookTool finds name on the PATH list pathEnv the way the generator's
// whichDir does, returning the executable's full path.
func lookTool(name, pathEnv string) (string, error) {
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("%s is not on PATH", name)
}

// lookNode finds node, which runs the fake providers. The suite cannot run
// without it, and a missing node fails it rather than skipping it.
func lookNode(pathEnv string) (string, error) {
	node, err := lookTool("node", pathEnv)
	if err != nil {
		return "", errors.New("node is not on PATH: the end-to-end parity suite (internal/e2e) " +
			"runs its fake claude and codex with node; install Node.js 20 or later and put it on PATH")
	}
	return node, nil
}

func TestLookNodeFailsClearlyWithoutNode(t *testing.T) {
	_, err := lookNode(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "node is not on PATH") {
		t.Fatalf("lookNode with no node on PATH = %v, want an error naming node", err)
	}
	if _, err := lookNode(""); err == nil {
		t.Fatal("lookNode with an empty PATH found node")
	}
}

// buildKalfa builds cmd/kalfa once into a temp directory.
func buildKalfa(t *testing.T) string {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		goTool = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	out := filepath.Join(t.TempDir(), "kalfa")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command(goTool, "build", "-o", out, "./cmd/kalfa")
	cmd.Dir = moduleRoot(t)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/kalfa: %v\n%s", err, b)
	}
	return out
}

// spellings is every spelling of a directory: as given, its real path and
// their 8.3 short forms.
func spellings(path string) []string {
	all := []string{path}
	seen := map[string]bool{path: true}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			all = append(all, s)
		}
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		add(real)
	}
	for _, p := range append([]string(nil), all...) {
		add(shortPath(p))
	}
	return all
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		target := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func makeShim(t *testing.T, bin, provider, node, fake string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		shim := fmt.Sprintf("@\"%s\" \"%s\" %s %%*\r\n", node, fake, provider)
		if err := os.WriteFile(filepath.Join(bin, provider+".cmd"), []byte(shim), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	shim := fmt.Sprintf("#!/bin/sh\nexec \"%s\" \"%s\" %s \"$@\"\n", node, fake, provider)
	if err := os.WriteFile(filepath.Join(bin, provider), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
}

func scenarioEnv(t *testing.T, root, bin, e2e, gitDir, nodeDir string) []string {
	t.Helper()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	gitconfig := filepath.Join(root, "gitconfig")
	config := "[user]\n\tname = Kalfa E2E\n\temail = e2e@example.com\n[commit]\n\tgpgsign = false\n[init]\n\tdefaultBranch = main\n"
	if err := os.WriteFile(gitconfig, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	dirs := []string{bin, gitDir, nodeDir}
	var env []string
	if runtime.GOOS == "windows" {
		systemRoot := os.Getenv("SystemRoot")
		if systemRoot == "" {
			systemRoot = `C:\Windows`
		}
		dirs = append(dirs, filepath.Join(systemRoot, "System32"))
		env = append(env, "SystemRoot="+systemRoot)
		for _, key := range []string{"ComSpec", "PATHEXT", "TEMP", "TMP"} {
			if v, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+v)
			}
		}
	}
	var unique []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if !seen[d] {
			seen[d] = true
			unique = append(unique, d)
		}
	}
	return append(env,
		"PATH="+strings.Join(unique, string(os.PathListSeparator)),
		"HOME="+home,
		"USERPROFILE="+home,
		"GIT_CONFIG_GLOBAL="+gitconfig,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_DATE="+fixedDate,
		"GIT_COMMITTER_DATE="+fixedDate,
		"TZ=UTC",
		"NO_COLOR=1",
		"KALFA_E2E_DIR="+e2e,
		// The scenarios' runs take no machine-wide gate slot (ADR 0331): they
		// would wait on each other and on every real Kalfa run of this user.
		process.InGateSlotEnv+"=test",
	)
}

func gitIn(t *testing.T, repo string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String()
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func removeAll(t *testing.T, dir string) {
	var err error
	for i := 0; i < 10; i++ {
		if err = os.RemoveAll(dir); err == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("could not remove %s: %v", dir, err)
}

// currentRunID is the runId of .kalfa/state.json, which a step's <RUN_ID>
// argument stands for.
func currentRunID(t *testing.T, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".kalfa", "state.json"))
	if err != nil {
		t.Fatalf("<RUN_ID> in a step, but .kalfa/state.json: %v", err)
	}
	var state struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(data, &state); err != nil || state.RunID == "" {
		t.Fatalf("<RUN_ID> in a step, but .kalfa/state.json has no runId (%v)", err)
	}
	return state.RunID
}

// runScenario sets the scenario up as the generator does and runs it through
// the binary at kalfa.
func runScenario(t *testing.T, name, kalfa, gitDir, node string) outcome {
	t.Helper()
	dir := filepath.Join(e2eDir(t), name)
	var sc scenario
	readJSON(t, filepath.Join(dir, "scenario.json"), &sc)

	root, err := os.MkdirTemp("", "kalfa-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAll(t, root) })
	repo := filepath.Join(root, "repo")
	bin := filepath.Join(root, "bin")
	e2e := filepath.Join(root, "e2e")
	for _, d := range []string{repo, bin, e2e} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var providers []string
	for p := range sc.Providers {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	fake := filepath.Join(e2eDir(t), "fake-provider.cjs")
	for _, p := range providers {
		data, err := json.Marshal(sc.Providers[p])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e2e, p+".json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		makeShim(t, bin, p, node, fake)
	}
	env := scenarioEnv(t, root, bin, e2e, gitDir, filepath.Dir(node))

	// "git": false leaves the repository directory a plain directory.
	gitRepo := sc.Git == nil || *sc.Git
	if gitRepo {
		gitIn(t, repo, env, "init", "-q")
	}
	writeFiles(t, repo, sc.Files)
	if gitRepo && sc.Commit {
		gitIn(t, repo, env, "add", "-A")
		gitIn(t, repo, env, "commit", "-q", "--allow-empty", "-m", "initial")
	}

	paths := Paths{Repo: spellings(repo), Tmp: append(spellings(root), spellings(os.TempDir())...)}
	norm := func(s string) string { return Normalize(s, paths) }

	var got outcome
	for _, step := range sc.Steps {
		if step.Args == nil {
			time.Sleep(time.Duration(step.SleepMs) * time.Millisecond)
			writeFiles(t, repo, step.Write)
			if step.Commit != nil {
				gitIn(t, repo, env, "add", "-A")
				gitIn(t, repo, env, "commit", "-q", "-m", *step.Commit)
			}
			continue
		}
		args := make([]string, len(step.Args))
		for i, arg := range step.Args {
			if strings.Contains(arg, "<RUN_ID>") {
				arg = strings.ReplaceAll(arg, "<RUN_ID>", currentRunID(t, repo))
			}
			args[i] = arg
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cmd := exec.CommandContext(ctx, kalfa, args...)
		cmd.Dir = repo
		cmd.Env = env
		stdin := ""
		if step.Stdin != nil {
			stdin = *step.Stdin
		}
		cmd.Stdin = strings.NewReader(stdin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		timedOut := ctx.Err() != nil
		cancel()
		code := 0
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && !timedOut:
			code = exit.ExitCode()
		case err != nil:
			t.Fatalf("kalfa %s: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(step.Args, " "), err, stdout.String(), stderr.String())
		}
		got.Steps = append(got.Steps, stepResult{Args: step.Args, Stdout: norm(stdout.String()), Stderr: norm(stderr.String()), ExitCode: code})
	}

	var runIDs []string
	if entries, err := os.ReadDir(filepath.Join(repo, ".kalfa", "runs")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				runIDs = append(runIDs, e.Name())
			}
		}
	}
	sort.Strings(runIDs)
	got.Files = map[string]string{}
	for _, rel := range sc.Collect.Files {
		resolved := rel
		if strings.Contains(rel, "<RUN_ID>") {
			if len(runIDs) > 1 {
				t.Fatalf("%s is ambiguous, there is more than one run: %s", rel, strings.Join(runIDs, ", "))
			}
			if len(runIDs) == 0 {
				t.Errorf("%s: no run directory under .kalfa/runs", rel)
				continue
			}
			resolved = strings.ReplaceAll(rel, "<RUN_ID>", runIDs[0])
		}
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(resolved)))
		if err != nil {
			t.Errorf("%s was not written: %v", rel, err)
			continue
		}
		text := string(data)
		if ComparedAsJSONValue(rel) {
			if text, err = CanonicalJSON(text); err != nil {
				t.Errorf("%s is not valid JSON: %v", rel, err)
				continue
			}
		}
		got.Files[rel] = norm(text)
	}

	got.Branches = []branch{}
	if sc.Collect.Branches {
		names := nonEmptyLines(gitIn(t, repo, env, "for-each-ref", "--format=%(refname:short)", "refs/heads"))
		sort.Strings(names)
		for _, name := range names {
			subjects := nonEmptyLines(gitIn(t, repo, env, "log", "--format=%s", name, "--"))
			for i := range subjects {
				subjects[i] = norm(subjects[i])
			}
			if subjects == nil {
				subjects = []string{}
			}
			got.Branches = append(got.Branches, branch{Name: norm(name), Subjects: subjects})
		}
	}

	got.ProviderCalls = map[string]int{}
	for _, p := range providers {
		data, err := os.ReadFile(filepath.Join(e2e, "calls-"+p+".log"))
		if err != nil {
			got.ProviderCalls[p] = 0
			continue
		}
		got.ProviderCalls[p] = len(nonEmptyLines(string(data)))
	}
	return got
}

// diffText describes where two texts first differ, line by line.
func diffText(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if i >= len(w) || i >= len(g) || wl != gl {
			return fmt.Sprintf("first difference at line %d:\n  want: %q\n   got: %q\n--- full output (got) ---\n%s\n--- full golden (want) ---\n%s", i+1, wl, gl, got, want)
		}
	}
	return "texts are equal"
}

func compare(t *testing.T, want, got outcome) {
	t.Helper()
	if len(got.Steps) != len(want.Steps) {
		t.Errorf("ran %d steps, the golden has %d", len(got.Steps), len(want.Steps))
	}
	for i := 0; i < len(want.Steps) && i < len(got.Steps); i++ {
		w, g := want.Steps[i], got.Steps[i]
		label := "kalfa " + strings.Join(w.Args, " ")
		if g.ExitCode != w.ExitCode {
			t.Errorf("step %d (%s): exit code %d, want %d", i+1, label, g.ExitCode, w.ExitCode)
		}
		if g.Stdout != w.Stdout {
			t.Errorf("step %d (%s): stdout differs, %s", i+1, label, diffText(w.Stdout, g.Stdout))
		}
		if g.Stderr != w.Stderr {
			t.Errorf("step %d (%s): stderr differs, %s", i+1, label, diffText(w.Stderr, g.Stderr))
		}
	}
	var names []string
	for name := range want.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		g, ok := got.Files[name]
		if !ok {
			continue // already reported as not written
		}
		if g != want.Files[name] {
			t.Errorf("file %s differs, %s", name, diffText(want.Files[name], g))
		}
	}
	for name := range got.Files {
		if _, ok := want.Files[name]; !ok {
			t.Errorf("file %s is collected but not in the golden", name)
		}
	}
	wb, _ := json.MarshalIndent(want.Branches, "", "  ")
	gb, _ := json.MarshalIndent(got.Branches, "", "  ")
	if !bytes.Equal(wb, gb) {
		t.Errorf("branches differ, %s", diffText(string(wb), string(gb)))
	}
	wc, _ := json.Marshal(want.ProviderCalls)
	gc, _ := json.Marshal(got.ProviderCalls)
	if !bytes.Equal(wc, gc) {
		t.Errorf("provider calls: got %s, want %s", gc, wc)
	}
}

// TestScenarios runs every scenario under testdata/parity/e2e through the Go
// binary and compares the outcome with the TypeScript golden next to it.
func TestScenarios(t *testing.T) {
	pathEnv := os.Getenv("PATH")
	node, err := lookNode(pathEnv)
	if err != nil {
		t.Fatal(err)
	}
	gitPath, err := lookTool("git", pathEnv)
	if err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	entries, err := os.ReadDir(e2eDir(t))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(e2eDir(t), e.Name(), "scenario.json")); e.IsDir() && err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatal("no scenarios under testdata/parity/e2e")
	}
	kalfa := buildKalfa(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			// Each scenario has its own root, and every process it starts
			// gets its environment through cmd.Env, so none touches the
			// test process's environment or working directory.
			t.Parallel()
			var want outcome
			readJSON(t, filepath.Join(e2eDir(t), name, "expected.json"), &want)
			got := runScenario(t, name, kalfa, filepath.Dir(gitPath), node)
			compare(t, want, got)
		})
	}
}
