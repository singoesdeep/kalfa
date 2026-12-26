package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
)

// stubProbe answers like working CLIs, a codex without image input, and
// counts how often it was asked.
type stubProbe struct{ calls atomic.Int32 }

func (p *stubProbe) probe(_ context.Context, binary string, args ...string) (string, error) {
	p.calls.Add(1)
	switch binary + " " + strings.Join(args, " ") {
	case "claude --version":
		return "2.1.354 (Claude Code)\n", nil
	case "codex --version":
		return "codex-cli 0.172.0\n", nil
	case "codex exec --help":
		return "Options:\n  --json\n", nil
	case "codex features list":
		return "image_generation  stable  true\n", nil
	}
	return "", errors.New("unexpected command")
}

// runProbed is runIn with the probe in place of the CLIs.
func runProbed(cwd string, probe *stubProbe, args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, Env{
		Cwd: cwd, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, CapabilityProbe: probe.probe,
	})
	return out.String(), errOut.String(), code
}

const (
	assetPlan = `{"version":1,"goal":"an icon","tasks":[{"id":"T1","title":"code"},` +
		`{"id":"T7","title":"icon","kind":"asset","criteria":["it reads as a hammer"]}]}`
	researchPlan = `{"version":1,"goal":"a survey","tasks":[{"id":"T2","title":"survey","kind":"research","criteria":["names a licence"]}]}`
	designPlan   = `{"version":1,"goal":"a page","tasks":[{"id":"T4","title":"page","kind":"design","output":"web/","criteria":["three panes"]}]}`

	claudeOnly  = "agents:\n  builder: { provider: claude }\n  reviewer: { provider: claude, model: opus }\n"
	claudeCodex = "agents:\n  builder: { provider: claude }\n  reviewer: { provider: codex }\n"
	webOn       = "policy:\n  web: true\n"
	researching = claudeOnly + "  researcher: { provider: claude }\n"
	noneSees    = "agents:\n  builder: { provider: claude, capabilities: [web] }\n  reviewer: { provider: codex }\n"
)

func TestValidateRouting(t *testing.T) {
	for _, tc := range []struct {
		name, config, plan string
		// stderr holds these when the plan is refused; stdout otherwise.
		want []string
		ok   bool
	}{
		{name: "no agent makes images", config: claudeOnly, plan: assetPlan, want: []string{"kalfa: ", "T7", "image_gen", "kalfa doctor"}},
		{name: "no researcher", config: claudeOnly + webOn, plan: researchPlan, want: []string{"T2", "web", "agents.researcher"}},
		{name: "web is off", config: researching, plan: researchPlan, want: []string{"T2", "policy.web is off", "policy.web: true"}},
		{name: "a researcher with web on", config: researching + webOn, plan: researchPlan, ok: true,
			want: []string{"  T2 (research): made by researcher (claude), reviewed by reviewer (claude:opus)\n"}},
		{name: "no reviewer sees", config: noneSees, plan: designPlan, want: []string{"T4", "reviewer cannot see images"}},
		{name: "a plan that can be carried out", config: claudeCodex, plan: assetPlan, ok: true,
			want: []string{"\n\n  T7 (asset): made by reviewer-vendor (codex), reviewed by builder (claude)\n\nok\n"}},
		{name: "a product its own model reviews", config: claudeCodex, plan: designPlan, ok: true,
			want: []string{"  T4 (design): made by builder (claude), reviewed by builder (claude) (the same model: a weaker review)\n",
				"  warning:  T4 (design): none of its gates declares image outputs", "saved under", "web/", "`outputs`", "`kalfa snap`"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "kalfa.yaml"), tc.config)
			writeFile(t, filepath.Join(dir, "kalfa.plan.json"), tc.plan)
			stdout, stderr, code := runProbed(dir, &stubProbe{}, "validate")
			got, other := stderr, stdout
			if tc.ok {
				got, other = stdout, stderr
			}
			if (code == 0) != tc.ok || other != "" {
				t.Fatalf("exit %d\nstdout %q\nstderr %q", code, stdout, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("no %q in:\n%s", want, got)
				}
			}
		})
	}
}

func TestValidateDesignScreenshotWarning(t *testing.T) {
	const shots = "gates:\n  - { name: unit, run: go test }\n  - { name: screens, run: snap, outputs: [\".shots/*.png\"] }\n"
	withGates := func(names string) string {
		return strings.Replace(designPlan, `"kind":"design"`, `"kind":"design","gates":`+names, 1)
	}
	for _, tc := range []struct {
		name, config, plan string
		warns              bool
	}{
		{"no gate has outputs", claudeOnly + "gates:\n  - { name: unit, run: go test }\n", designPlan, true},
		{"the outputs are not images", claudeOnly + "gates:\n  - { name: unit, run: x, outputs: [\"cover/*.html\"] }\n", designPlan, true},
		{"a gate declares images", claudeOnly + shots, designPlan, false},
		{"the task lists that gate", claudeOnly + shots, withGates(`["screens"]`), false},
		{"the task lists only another gate", claudeOnly + shots, withGates(`["unit"]`), true},
		{"a build task", claudeOnly, onePlan, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "kalfa.yaml"), tc.config)
			writeFile(t, filepath.Join(dir, "kalfa.plan.json"), tc.plan)
			stdout, stderr, code := runProbed(dir, &stubProbe{}, "validate")
			if code != 0 || stderr != "" || !strings.HasSuffix(stdout, "\nok\n") {
				t.Fatalf("exit %d\nstdout %q\nstderr %q", code, stdout, stderr)
			}
			if got := strings.Contains(stdout, "declares image outputs"); got != tc.warns {
				t.Errorf("warns = %v, want %v:\n%s", got, tc.warns, stdout)
			}
		})
	}
}

func TestOnlyBuildTasksStartNoProbe(t *testing.T) {
	base := realTempDir(t)
	repo := runRepo(t, base, worktreeConfig(base, ""), onePlan)
	builtFile(t)
	probe := &stubProbe{}
	if stdout, stderr, code := runProbed(repo, probe, "validate"); code != 0 {
		t.Fatalf("validate exit %d:\n%s\n%s", code, stdout, stderr)
	}
	if stdout, stderr, code := runProbed(repo, probe, "run"); code != 0 {
		t.Fatalf("run exit %d:\n%s\n%s", code, stdout, stderr)
	}
	if n := probe.calls.Load(); n != 0 {
		t.Errorf("%d probes were started", n)
	}
}

func TestRunRefusesAPlanNobodyCanCarryOut(t *testing.T) {
	base := realTempDir(t)
	hook, payloadPath := notifyHook(t)
	repo := runRepo(t, base, claudeOnly+"isolation:\n  dir: "+yamlString(filepath.Join(base, "worktrees"))+
		"\nnotify:\n  command: "+yamlString(hook)+"\n  on: [failed]\n", assetPlan)
	refused := func(args ...string) {
		t.Helper()
		probe := &stubProbe{}
		stdout, stderr, code := runProbed(repo, probe, args...)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "T7 (asset) needs image_gen") {
			t.Fatalf("%v: exit %d\nstdout %q\nstderr %q", args, code, stdout, stderr)
		}
		if probe.calls.Load() == 0 {
			t.Error("nothing was probed")
		}
	}
	refused("run")
	if payload := readPayload(t, payloadPath); payload["event"] != "failed" {
		t.Errorf("payload: %v", payload)
	}
	for _, path := range []string{
		filepath.Join(repo, ".kalfa", "state.json"), filepath.Join(repo, ".kalfa", "runs"), filepath.Join(base, "worktrees"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s was created", path)
		}
	}
	if branches := gitIn(t, repo, "branch", "--list", "kalfa/*"); branches != "" {
		t.Errorf("branches: %s", branches)
	}

	// A run that was interrupted is refused on resume, and left as it was.
	store, err := state.NewStateStore(repo, "20261201-010203", "kalfa.plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mode := "worktree"
	if err := store.SetRunMeta(state.RunMeta{Isolation: &mode}); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, filepath.Join(repo, ".kalfa", "state.json"))
	refused("run", "--run-id", "20261201-010203")
	if after := readFile(t, filepath.Join(repo, ".kalfa", "state.json")); after != before {
		t.Errorf("state.json changed:\n%s", after)
	}
}
