package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/browser"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findCheck(report DoctorReport, id string) (Check, bool) {
	for _, c := range report.Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

func notFoundProbe(context.Context, string) (ProbeResult, error) {
	return ProbeResult{Found: false}, nil
}

// noCapabilityProbe stands in for the CLIs in tests that are not about
// capabilities.
func noCapabilityProbe(context.Context, string, ...string) (string, error) {
	return "", errors.New("stubbed")
}

// stubBrowser stands in for the machine's browsers in tests that are not
// about them.
func stubBrowser() (browser.Browser, error) {
	return browser.Browser{Name: "Stub", Path: "/stub/browser"}, nil
}

// Ports describe('runDoctor git-clean check and .kalfa/ state') of
// tests/doctor.test.ts.
func TestRunDoctorGitCleanCheckAndKalfaState(t *testing.T) {
	makeRepo := func(t *testing.T) string {
		t.Helper()
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		runGit(t, repo, "config", "user.email", "test@example.com")
		runGit(t, repo, "config", "user.name", "Test")
		runGit(t, repo, "config", "commit.gpgsign", "false")
		runGit(t, repo, "config", "core.autocrlf", "false")
		writeTestFile(t, filepath.Join(repo, "docs", "SPEC.md"), "# spec\n")
		writeTestFile(t, filepath.Join(repo, ".kalfa", "old.json"), "{}\n")
		runGit(t, repo, "add", "-f", ".")
		runGit(t, repo, "commit", "-q", "-m", "state committed before the ignore file existed")
		return repo
	}

	gitClean := func(t *testing.T, repo string) Check {
		t.Helper()
		report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: notFoundProbe, FindBrowser: stubBrowser})
		if err != nil {
			t.Fatal(err)
		}
		check, ok := findCheck(report, "git-clean")
		if !ok {
			t.Fatal("no git-clean check in the doctor report")
		}
		return check
	}

	t.Run("reports ok when the only change is an unstaged edit to a tracked .kalfa/ file", func(t *testing.T) {
		repo := makeRepo(t)
		// An unstaged edit's status line starts with a space; slicing the
		// path off a trimmed first line read it as "kalfa/old.json" and failed.
		writeTestFile(t, filepath.Join(repo, ".kalfa", "old.json"), "{\"changed\":true}\n")

		check := gitClean(t, repo)

		if check.Status != StatusOK {
			t.Errorf("status = %q, want ok (%+v)", check.Status, check)
		}
		if check.Detail != "clean" {
			t.Errorf("detail = %q, want %q", check.Detail, "clean")
		}
	})

	t.Run("fails on a staged rename of a project file into .kalfa/", func(t *testing.T) {
		repo := makeRepo(t)
		runGit(t, repo, "mv", "docs/SPEC.md", ".kalfa/SPEC.md")

		check := gitClean(t, repo)

		if check.Status != StatusFail {
			t.Errorf("status = %q, want fail (%+v)", check.Status, check)
		}
		if check.Detail != "1 uncommitted change" {
			t.Errorf("detail = %q, want %q", check.Detail, "1 uncommitted change")
		}
		if joined := strings.Join(check.Lines, "\n"); !strings.Contains(joined, "docs/SPEC.md -> .kalfa/SPEC.md") {
			t.Errorf("lines = %q, want them to contain %q", joined, "docs/SPEC.md -> .kalfa/SPEC.md")
		}
	})

	t.Run("fails on a staged rename of a tracked .kalfa/ file out into docs/", func(t *testing.T) {
		repo := makeRepo(t)
		// The formatted line is "R  .kalfa/old.json -> docs/old.json": a
		// filter on the sliced line text sees a path starting with ".kalfa/"
		// and drops a change that puts a new file into the project.
		runGit(t, repo, "mv", ".kalfa/old.json", "docs/old.json")

		check := gitClean(t, repo)

		if check.Status != StatusFail {
			t.Errorf("status = %q, want fail (%+v)", check.Status, check)
		}
		if check.Detail != "1 uncommitted change" {
			t.Errorf("detail = %q, want %q", check.Detail, "1 uncommitted change")
		}
		if joined := strings.Join(check.Lines, "\n"); !strings.Contains(joined, ".kalfa/old.json -> docs/old.json") {
			t.Errorf("lines = %q, want them to contain %q", joined, ".kalfa/old.json -> docs/old.json")
		}
	})
}

// Ports describe('kalfa doctor and the planner') of
// tests/planner-config.test.ts. The config is the YAML the TypeScript
// writes with stringify; only the builder's CLI is on PATH.
func TestKalfaDoctorAndThePlanner(t *testing.T) {
	type planner struct{ provider, model string }

	doctor := func(t *testing.T, p *planner, builder string) (DoctorReport, []string) {
		t.Helper()
		repo := t.TempDir()
		yaml := "agents:\n  builder:\n    provider: " + builder + "\n"
		if p != nil {
			yaml += "  planner:\n    provider: " + p.provider + "\n    model: " + p.model + "\n"
		}
		yaml += "policy:\n  review: false\n"
		writeTestFile(t, filepath.Join(repo, "kalfa.yaml"), yaml)

		var mu sync.Mutex
		var probed []string
		probe := func(_ context.Context, binary string) (ProbeResult, error) {
			mu.Lock()
			probed = append(probed, binary)
			mu.Unlock()
			if binary == builder {
				return ProbeResult{Found: true, Version: "1.0.0"}, nil
			}
			return ProbeResult{Found: false}, nil
		}
		report, err := RunDoctor(context.Background(), DoctorOptions{
			Cwd: repo, Probe: probe, CapabilityProbe: noCapabilityProbe, FindBrowser: stubBrowser,
		})
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return report, slices.Clone(probed)
	}

	status := func(report DoctorReport, id string) CheckStatus {
		c, _ := findCheck(report, id)
		return c.Status
	}
	configLines := func(t *testing.T, report DoctorReport) []string {
		t.Helper()
		c, ok := findCheck(report, "config")
		if !ok {
			t.Fatal("no config check in the doctor report")
		}
		return c.Lines
	}

	t.Run("shows a configured codex planner and requires the codex CLI", func(t *testing.T) {
		report, probed := doctor(t, &planner{provider: "codex", model: "gpt-planner"}, "claude")
		if lines := configLines(t, report); !slices.Contains(lines, "planner   codex (gpt-planner)") {
			t.Errorf("config lines = %q, want %q", lines, "planner   codex (gpt-planner)")
		}
		if got := status(report, "cli-codex"); got != StatusFail {
			t.Errorf("cli-codex status = %q, want fail", got)
		}
		if !slices.Contains(probed, "codex") {
			t.Errorf("probed = %q, want codex among them", probed)
		}
	})

	t.Run("shows the default claude planner when none is configured", func(t *testing.T) {
		report, _ := doctor(t, nil, "claude")
		if lines := configLines(t, report); !slices.Contains(lines, "planner   claude (default)") {
			t.Errorf("config lines = %q, want %q", lines, "planner   claude (default)")
		}
		if got := status(report, "cli-codex"); got == StatusFail {
			t.Errorf("cli-codex status = %q, want anything but fail", got)
		}
		if got := status(report, "cli-claude"); got != StatusOK {
			t.Errorf("cli-claude status = %q, want ok", got)
		}
	})

	t.Run("requires the claude CLI for the default planner under a codex builder", func(t *testing.T) {
		report, _ := doctor(t, nil, "codex")
		if lines := configLines(t, report); !slices.Contains(lines, "planner   claude (default)") {
			t.Errorf("config lines = %q, want %q", lines, "planner   claude (default)")
		}
		if got := status(report, "cli-claude"); got != StatusFail {
			t.Errorf("cli-claude status = %q, want fail", got)
		}
		if got := status(report, "cli-codex"); got != StatusOK {
			t.Errorf("cli-codex status = %q, want ok", got)
		}
	})
}

// A gate whose head token resolves nowhere: required by default, so a fail
// with buildGateChecks's detail and remedy from src/doctor/doctor.ts.
func TestRunDoctorUnresolvableGate(t *testing.T) {
	t.Run("fails a required gate whose head token is not on PATH", func(t *testing.T) {
		repo := t.TempDir()
		writeTestFile(t, filepath.Join(repo, "kalfa.yaml"),
			"agents:\n  builder:\n    provider: claude\n"+
				"gates:\n  - name: lint\n    run: kalfa-doctor-no-such-tool --check\n"+
				"policy:\n  review: false\n")

		report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: notFoundProbe, FindBrowser: stubBrowser})
		if err != nil {
			t.Fatal(err)
		}
		check, ok := findCheck(report, "gate:lint")
		if !ok {
			t.Fatalf("no gate:lint check in %+v", report.Checks)
		}
		want := Check{
			ID:     "gate:lint",
			Label:  "gate lint",
			Status: StatusFail,
			Detail: "`kalfa-doctor-no-such-tool` is not on PATH",
			Remedy: "install it, or fix the `run` command — an unrunnable required gate fails every attempt, " +
				"and the runner blames the builder for it and burns every retry",
		}
		if check.ID != want.ID || check.Label != want.Label || check.Status != want.Status ||
			check.Detail != want.Detail || check.Remedy != want.Remedy || check.Lines != nil {
			t.Errorf("check = %+v, want %+v", check, want)
		}
		if report.OK {
			t.Error("report.OK = true, want false with a failing required gate")
		}
	})
}

// Ports tests/parallel.test.ts "doctor fails a config with parallel > 1 and
// isolation.mode: none".
func TestRunDoctorParallelNeedsWorktrees(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	writeTestFile(t, filepath.Join(repo, "kalfa.yaml"),
		"agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  parallel: 2\nisolation:\n  mode: none\n")

	report, err := RunDoctor(context.Background(), DoctorOptions{Cwd: repo, Probe: notFoundProbe, FindBrowser: stubBrowser})
	if err != nil {
		t.Fatal(err)
	}
	if report.OK {
		t.Error("report.OK = true, want false")
	}
	checks, err := json.Marshal(report.Checks)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(checks), "needs isolation.mode: worktree") {
		t.Errorf("checks = %s, want one that says the config needs isolation.mode: worktree", checks)
	}
}

func TestRunDoctorCapabilities(t *testing.T) {
	const yaml = "agents:\n" +
		"  builder:\n    provider: claude\n" +
		"  reviewer:\n    provider: codex\n    sandbox: read-only\n    capabilities: [see, image_gen]\n" +
		"  artist:\n    provider: command\n    command: gen {prompt_file} {output_dir}\n    capabilities: [image_gen]\n" +
		"gates:\n  - name: vcs\n    run: git --version\n" +
		"isolation:\n  mode: none\n"
	const plan = `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"t","acceptance":["a"]}]}`

	codexHelp := ""
	run := func(t *testing.T, yaml string, probe func(context.Context, string) (ProbeResult, error)) (DoctorReport, []string) {
		t.Helper()
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		runGit(t, repo, "config", "user.email", "test@example.com")
		runGit(t, repo, "config", "user.name", "Test")
		runGit(t, repo, "config", "commit.gpgsign", "false")
		writeTestFile(t, filepath.Join(repo, "kalfa.yaml"), yaml)
		writeTestFile(t, filepath.Join(repo, "kalfa.plan.json"), plan)
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-q", "-m", "start")
		var asked []string
		report, err := RunDoctor(context.Background(), DoctorOptions{
			Cwd: repo, Probe: probe, FindBrowser: stubBrowser,
			CapabilityProbe: func(_ context.Context, binary string, args ...string) (string, error) {
				command := binary + " " + strings.Join(args, " ")
				asked = append(asked, command)
				switch command {
				case "codex exec --help":
					return "  -i, --image <FILE>...\n", nil
				case "codex features list":
					return "image_generation  stable  true\n", nil
				case "codex --help":
					if codexHelp != "" {
						return codexHelp, nil
					}
				}
				return "", errors.New("unexpected command")
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return report, asked
	}
	found := func(context.Context, string) (ProbeResult, error) {
		return ProbeResult{Found: true, Version: "1.0.0"}, nil
	}

	t.Run("prints one line per configured agent and stays ok", func(t *testing.T) {
		report, asked := run(t, yaml, found)
		check, _ := findCheck(report, "capabilities")
		want := []string{
			"builder (claude): see probed, web probed, image_gen not available",
			"reviewer (codex): see probed, web not available, image_gen not available",
			"artist (command): see not available, web not available, image_gen declared",
		}
		if check.Status != StatusOK || !slices.Equal(check.Lines, want) {
			t.Errorf("check = %+v, want ok with lines %q", check, want)
		}
		if !strings.Contains(check.Detail, "reviewer image_gen: codex has image_generation enabled, but") {
			t.Errorf("detail = %q, want why the reviewer has no image_gen", check.Detail)
		}
		if !report.OK {
			t.Errorf("report.OK = false, want true: %+v", report.Checks)
		}
		// The versions come from Probe, not from a second run.
		if want := []string{"codex exec --help", "codex features list", "codex --help"}; !slices.Equal(asked, want) {
			t.Errorf("capability probe ran %q, want %q", asked, want)
		}
		if i := slices.IndexFunc(report.Checks, func(c Check) bool { return c.ID == "capabilities" }); report.Checks[i-1].ID != "config" {
			t.Errorf("capabilities comes after %q, want config", report.Checks[i-1].ID)
		}
	})

	t.Run("a codex whose help lists --search has web", func(t *testing.T) {
		codexHelp = "      --search\n          Enable live web search\n"
		defer func() { codexHelp = "" }()
		report, _ := run(t, strings.Replace(yaml, "capabilities: [see, image_gen]", "capabilities: [see, web]", 1), found)
		check, _ := findCheck(report, "capabilities")
		if want := "reviewer (codex): see probed, web probed, image_gen not available"; !slices.Contains(check.Lines, want) {
			t.Errorf("lines = %q, want %q", check.Lines, want)
		}
	})

	t.Run("an agent whose CLI is broken has nothing, and nothing more is run", func(t *testing.T) {
		report, asked := run(t, yaml, func(context.Context, string) (ProbeResult, error) {
			return ProbeResult{Found: true, Error: "timed out after 10000ms"}, nil
		})
		check, _ := findCheck(report, "capabilities")
		if check.Status != StatusOK || len(check.Lines) != 3 ||
			check.Lines[0] != "builder (claude): see not available, web not available, image_gen not available" {
			t.Errorf("check = %+v", check)
		}
		if len(asked) != 0 {
			t.Errorf("capability probe ran %q, want nothing", asked)
		}
	})

	t.Run("is skipped when the config does not load", func(t *testing.T) {
		report, asked := run(t, "agents: 1\n", found)
		check, _ := findCheck(report, "capabilities")
		if check.Status != StatusSkip || len(asked) != 0 {
			t.Errorf("check = %+v after %q, want a skip and no probe", check, asked)
		}
	})
}

func TestRunDoctorBrowser(t *testing.T) {
	const base = "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\nisolation:\n  mode: none\n"
	const plan = `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"t","acceptance":["a"]}]}`
	// The first word of every gate resolves, so that only the browser can
	// fail the report.
	const plainGate = "gates:\n  - name: vcs\n    run: git --version\n"
	const snapGates = plainGate +
		"  - name: screens\n    run: git --version && kalfa snap http://127.0.0.1:1/\n" +
		"  - name: extra\n    required: false\n    run: git --version && kalfa snap http://127.0.0.1:1/x\n"
	const optionalGate = "gates:\n  - name: extra\n    required: false\n    run: git --version && kalfa snap http://127.0.0.1:1/x\n"
	const remedy = "install Chrome, Edge, Chromium or Brave, or set KALFA_BROWSER to the path of one"

	unresolved := errors.New(`KALFA_BROWSER is "nope", which is neither a file nor a command on PATH`)
	finds := func(b browser.Browser, err error) func() (browser.Browser, error) {
		return func() (browser.Browser, error) { return b, err }
	}

	cases := []struct {
		name   string
		yaml   string
		find   func() (browser.Browser, error)
		status CheckStatus
		detail string
		lines  []string
		remedy string
		ok     bool
	}{
		{"found", base + snapGates, finds(browser.Browser{Name: "Edge", Path: "/opt/edge"}, nil),
			StatusOK, "Edge  /opt/edge", nil, "", true},
		{"none, and no gate needs one", base + plainGate, finds(browser.Browser{}, browser.ErrNotFound),
			StatusWarn, browser.ErrNotFound.Error(), nil, remedy + " — only screenshots with `kalfa snap` need it", true},
		{"KALFA_BROWSER does not resolve, and no gate needs one", base + plainGate, finds(browser.Browser{}, unresolved),
			StatusWarn, unresolved.Error(), nil, remedy + " — only screenshots with `kalfa snap` need it", true},
		{"none, and gates need one", base + snapGates, finds(browser.Browser{}, browser.ErrNotFound),
			StatusFail, browser.ErrNotFound.Error(), []string{"gates that use `kalfa snap`: screens, extra"},
			remedy + " — these gates cannot take their screenshots without it", false},
		{"KALFA_BROWSER does not resolve, and an optional gate needs one", base + optionalGate, finds(browser.Browser{}, unresolved),
			StatusFail, unresolved.Error(), []string{"gates that use `kalfa snap`: extra"},
			remedy + " — these gates cannot take their screenshots without it", false},
		{"none, and the config does not load", "agents: 1\n" + snapGates, finds(browser.Browser{}, browser.ErrNotFound),
			StatusWarn, browser.ErrNotFound.Error(), nil, remedy + " — only screenshots with `kalfa snap` need it", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := t.TempDir()
			runGit(t, repo, "init", "-q")
			runGit(t, repo, "config", "user.email", "test@example.com")
			runGit(t, repo, "config", "user.name", "Test")
			runGit(t, repo, "config", "commit.gpgsign", "false")
			writeTestFile(t, filepath.Join(repo, "kalfa.yaml"), c.yaml)
			writeTestFile(t, filepath.Join(repo, "kalfa.plan.json"), plan)
			runGit(t, repo, "add", ".")
			runGit(t, repo, "commit", "-q", "-m", "start")

			report, err := RunDoctor(context.Background(), DoctorOptions{
				Cwd: repo,
				Probe: func(context.Context, string) (ProbeResult, error) {
					return ProbeResult{Found: true, Version: "1.0.0"}, nil
				},
				CapabilityProbe: noCapabilityProbe,
				FindBrowser:     c.find,
			})
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(report.Checks, func(c Check) bool { return c.ID == "browser" })
			if i < 1 || report.Checks[i-1].ID != "capabilities" {
				t.Fatalf("no browser check directly after capabilities: %+v", report.Checks)
			}
			check := report.Checks[i]
			if check.Label != "browser" || check.Status != c.status || check.Detail != c.detail ||
				!slices.Equal(check.Lines, c.lines) || check.Remedy != c.remedy {
				t.Errorf("check = %+v, want %s %q %q %q", check, c.status, c.detail, c.lines, c.remedy)
			}
			if report.OK != c.ok {
				t.Errorf("report.OK = %v, want %v: %+v", report.OK, c.ok, report.Checks)
			}
		})
	}
}

func TestUsesSnap(t *testing.T) {
	for run, want := range map[string]bool{
		"kalfa snap http://127.0.0.1:1/":            true,
		"kalfa.exe snap http://127.0.0.1:1/":        true,
		"kalfa  \tsnap x":                           true,
		"kalfa snap":                                true,
		"npm run build && kalfa snap x":             true,
		"npm run build&&kalfa snap x":               true,
		"true;kalfa snap x":                         true,
		"true|kalfa snap x":                         true,
		"(kalfa snap x)":                            true,
		"npm run build\nkalfa snap x":               true,
		"./bin/kalfa snap x":                        true,
		`C:\bin\kalfa.exe snap x`:                   true,
		`"C:\Program Files\kalfa\kalfa.exe" snap x`: true,
		`sh -c "kalfa snap x"`:                      true,
		"sh -c 'kalfa snap'":                        true,
		"":                                          false,
		"mykalfa snap x":                            false,
		"my-kalfa snap x":                           false,
		"kalfa snapshot x":                          false,
		"kalfa snap-all x":                          false,
		"kalfa.cmd snap x":                          false,
		"kalfasnap x":                               false,
		"kalfa validate && snap x":                  false,
		"npm run screens":                           false,
	} {
		if got := usesSnap(run); got != want {
			t.Errorf("usesSnap(%q) = %v, want %v", run, got, want)
		}
	}
}
