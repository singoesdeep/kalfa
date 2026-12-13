package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The expected reports below are the stdout of the TypeScript
// `kalfa validate -c kalfa.yaml -p <plan>` for the same files, with the
// config and plan paths replaced by {CONFIG} and {PLAN}.
func TestRenderValidate(t *testing.T) {
	cases := []struct {
		name string
		// config is the kalfa.yaml text; empty means the repository's own.
		config   string
		planFile string
		plan     string
		want     string
	}{
		{
			name:     "the repository kalfa.yaml and a diamond plan",
			planFile: "plan.json",
			plan:     "{\"version\":1,\"goal\":\"Port the validate report\",\"tasks\":[\n{\"id\":\"A\",\"title\":\"Schema\",\"files\":[\"a.go\"]},\n{\"id\":\"B\",\"title\":\"Waves\",\"deps\":[\"A\"],\"files\":[\"b.go\"]},\n{\"id\":\"C\",\"title\":\"Report\",\"deps\":[\"A\",\"B\"],\"files\":[\"b.go\",\"c.go\"]}]}\n",
			want: "config  {CONFIG}\n" +
				"  builder   claude (opus)\n" +
				"  reviewer  claude (fable)\n" +
				"  warning:  builder and reviewer are the same vendor (claude) — a same-vendor review is weaker.\n" +
				"            Different models (opus builds, fable reviews) help.\n" +
				"            A different vendor is still better if you have one.\n" +
				"  gates     gofmt, go-vet, go-test\n" +
				"  protected 6 pattern(s) — test changes get flagged\n" +
				"  evidence  per-attempt artifacts under .kalfa/runs/<run-id>/\n" +
				"  notify    (none — you will have to watch with `kalfa status --watch`)\n" +
				"  autopilot fix_severity=major max_rounds=6 stall_rounds=2 max_cost_usd=null\n" +
				"\n" +
				"plan    {PLAN}\n" +
				"  goal      Port the validate report\n" +
				"  tasks     3, execution order:\n" +
				"     1. A: Schema   [2 skipped if it blocks]\n" +
				"     2. B: Waves  <- A   [1 skipped if it blocks]\n" +
				"     3. C: Report  <- A, B\n" +
				"  note:     A carries the most — 2 tasks would be skipped\n" +
				"            if it blocked. Worth being sure they all really need it.\n" +
				"  note:     2 dependencies connect tasks that share no declared files:\n" +
				"              B <- A   (b.go vs a.go)\n" +
				"              C <- A   (b.go, c.go vs a.go)\n" +
				"            That can be legitimate — a task may import what an earlier one\n" +
				"            wrote without touching its files — but it is where an invented\n" +
				"            dependency shows up.\n" +
				"\n" +
				"  parallel schedule — every task depends on the one before; nothing could run at once:\n" +
				"      wave 1: A\n" +
				"      wave 2: B\n" +
				"      wave 3: C\n" +
				"\n" +
				"ok\n",
		},
		{
			name:     "no gates and no reviewer",
			config:   "agents:\n  builder:\n    provider: codex\n    sandbox: workspace-write\ngates: []\npolicy:\n  review: false\n  protected_paths: []\nobservability:\n  artifacts: false\n",
			planFile: "plan.json",
			plan:     "{\"version\":1,\"goal\":\"Two steps\",\"tasks\":[{\"id\":\"T1\",\"title\":\"First\"},{\"id\":\"T2\",\"title\":\"Second\",\"deps\":[\"T1\"]}]}\n",
			want: "config  {CONFIG}\n" +
				"  builder   codex\n" +
				"  reviewer  (none — review disabled)\n" +
				"  gates     (none)\n" +
				"  protected (none — a task can rewrite your tests unremarked)\n" +
				"  warning:  no gates configured. Without machine checks, nothing verifies\n" +
				"            the work but the reviewer. Add at least a typecheck and tests.\n" +
				"  evidence  (off — a blocking finding will not be checkable against the diff it was about)\n" +
				"  notify    (none — you will have to watch with `kalfa status --watch`)\n" +
				"  autopilot fix_severity=major max_rounds=6 stall_rounds=2 max_cost_usd=null\n" +
				"\n" +
				"plan    {PLAN}\n" +
				"  goal      Two steps\n" +
				"  tasks     2, execution order:\n" +
				"     1. T1: First   [1 skipped if it blocks]\n" +
				"     2. T2: Second  <- T1\n" +
				"\n" +
				"  parallel schedule — every task depends on the one before; nothing could run at once:\n" +
				"      wave 1: T1\n" +
				"      wave 2: T2\n" +
				"\n" +
				"ok\n",
		},
		{
			name:     "an acceptEdits builder",
			config:   "agents:\n  builder:\n    provider: claude\n    model: sonnet\n    permission_mode: acceptEdits\n    allowed_tools: [Read, Edit]\n  reviewer:\n    provider: codex\n    sandbox: read-only\ngates:\n  - name: test\n    run: npm test\nobservability:\n  capture_prompts: true\nnotify:\n  command: 'printf \"kalfa — finished ✓ 🎉 done\" ; echo \"café ünïcødé 🚀🚀🚀 tail beyond sixty units\"'\n  on: [blocked, failed]\nautopilot:\n  max_cost_usd: 2.5\n",
			planFile: "plan.yaml",
			plan:     "version: 1\ngoal: One task\ntasks:\n  - id: only\n    title: The only task\n",
			want: "config  {CONFIG}\n" +
				"  builder   claude (sonnet)\n" +
				"  warning:  builder uses permission_mode acceptEdits, which auto-approves\n" +
				"            edits but NOT Bash. Unattended, it will stop and ask for approval\n" +
				"            before it can run your tests, and report that as a finished task.\n" +
				"            Use bypassPermissions, or list Bash in allowed_tools.\n" +
				"  reviewer  codex\n" +
				"  gates     test\n" +
				"  protected 7 pattern(s) — test changes get flagged\n" +
				"  evidence  per-attempt artifacts under .kalfa/runs/<run-id>/ (prompts captured)\n" +
				"  notify    on blocked, failed — printf \"kalfa — finished ✓ 🎉 done\" ; echo \"café ünïcødé 🚀\uFFFD\n" +
				"  autopilot fix_severity=major max_rounds=6 stall_rounds=2 max_cost_usd=2.5\n" +
				"\n" +
				"plan    {PLAN}\n" +
				"  goal      One task\n" +
				"  tasks     1, execution order:\n" +
				"     1. only: The only task\n" +
				"\n" +
				"  parallel schedule — every task depends on the one before; nothing could run at once:\n" +
				"      wave 1: only\n" +
				"\n" +
				"ok\n",
		},
		{
			name:     "a same-vendor reviewer",
			config:   "agents:\n  builder:\n    provider: claude\n    permission_mode: bypassPermissions\n  reviewer:\n    provider: claude\ngates:\n  - name: typecheck\n    run: npm run typecheck\n  - name: test\n    run: npm test\npolicy:\n  max_chain_cost_usd: 40\n",
			planFile: "plan.json",
			plan:     "{\"version\":1,\"goal\":\"Chain\",\"tasks\":[{\"id\":\"T1\",\"title\":\"One\"},{\"id\":\"T2\",\"title\":\"Two\",\"deps\":[\"T1\"]},{\"id\":\"T3\",\"title\":\"Three\",\"deps\":[\"T2\"]}]}\n",
			want: "config  {CONFIG}\n" +
				"  builder   claude\n" +
				"  reviewer  claude\n" +
				"  warning:  builder and reviewer are the same vendor (claude) — a same-vendor review is weaker.\n" +
				"            They are also the same model (the CLI default): the weakest case — the reviewer shares whatever misunderstanding produced the bug.\n" +
				"            Use a different model for the reviewer at least (e.g. builder sonnet, reviewer opus); a different vendor is better if you have one.\n" +
				"  gates     typecheck, test\n" +
				"  protected 7 pattern(s) — test changes get flagged\n" +
				"  evidence  per-attempt artifacts under .kalfa/runs/<run-id>/\n" +
				"  notify    (none — you will have to watch with `kalfa status --watch`)\n" +
				"  autopilot fix_severity=major max_rounds=6 stall_rounds=2 max_cost_usd=40\n" +
				"\n" +
				"plan    {PLAN}\n" +
				"  goal      Chain\n" +
				"  tasks     3, execution order:\n" +
				"     1. T1: One   [2 skipped if it blocks]\n" +
				"     2. T2: Two  <- T1   [1 skipped if it blocks]\n" +
				"     3. T3: Three  <- T2\n" +
				"  warning:  this plan is a strict linear chain — every task depends on exactly\n" +
				"            the one before it. Planners produce that shape by default and it is\n" +
				"            rarely the real graph. It also has no slack: the first task to block\n" +
				"            takes every task after it down with it, needed or not.\n" +
				"            Read each `deps` and delete the ones that are not real.\n" +
				"\n" +
				"  parallel schedule — every task depends on the one before; nothing could run at once:\n" +
				"      wave 1: T1\n" +
				"      wave 2: T2\n" +
				"      wave 3: T3\n" +
				"\n" +
				"ok\n",
		},
		{
			name:     "parallel 2 with an isolation setup",
			config:   "agents:\n  builder:\n    provider: claude\n    model: opus\n    permission_mode: bypassPermissions\n  reviewer:\n    provider: codex\n    model: gpt-5\n    sandbox: read-only\ngates:\n  - name: test\n    run: npm test\npolicy:\n  parallel: 2\nisolation:\n  mode: worktree\n  setup: [\"npm ci\", \"npm run build\"]\n",
			planFile: "plan.json",
			plan:     "{\"version\":1,\"goal\":\"Fan out\",\"tasks\":[\n{\"id\":\"A\",\"title\":\"a\"},{\"id\":\"B\",\"title\":\"b\"},{\"id\":\"C\",\"title\":\"c\",\"deps\":[\"A\"]},\n{\"id\":\"D\",\"title\":\"d\",\"deps\":[\"A\",\"C\"]},{\"id\":\"E\",\"title\":\"e\",\"deps\":[\"B\"]}]}\n",
			want: "config  {CONFIG}\n" +
				"  builder   claude (opus)\n" +
				"  reviewer  codex (gpt-5)\n" +
				"  gates     test\n" +
				"  protected 7 pattern(s) — test changes get flagged\n" +
				"  evidence  per-attempt artifacts under .kalfa/runs/<run-id>/\n" +
				"  notify    (none — you will have to watch with `kalfa status --watch`)\n" +
				"  autopilot fix_severity=major max_rounds=6 stall_rounds=2 max_cost_usd=null\n" +
				"\n" +
				"plan    {PLAN}\n" +
				"  goal      Fan out\n" +
				"  tasks     5, execution order:\n" +
				"     1. A: a   [2 skipped if it blocks]\n" +
				"     2. B: b   [1 skipped if it blocks]\n" +
				"     3. C: c  <- A   [1 skipped if it blocks]\n" +
				"     4. D: d  <- A, C\n" +
				"     5. E: e  <- B\n" +
				"  note:     A carries the most — 2 tasks would be skipped\n" +
				"            if it blocked. Worth being sure they all really need it.\n" +
				"\n" +
				"  parallel schedule (policy.parallel: 2) — up to 2 at once:\n" +
				"      wave 1: A, B\n" +
				"      wave 2: C, E\n" +
				"      wave 3: D\n" +
				"    each task's worktree runs setup first: npm ci && npm run build\n" +
				"    heavy gates take one of 1 gate slot(s) (policy.gate_slots): test\n" +
				"    gates and agents get KALFA_LANES=2; GOMAXPROCS, GOFLAGS -p and VITEST_MAX_WORKERS\n" +
				"    default to logical CPUs / 2\n" +
				"\n" +
				"ok\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tempDir(t)
			config := tc.config
			if config == "" {
				data, err := os.ReadFile(filepath.Join("..", "..", "kalfa.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				config = string(data)
			}
			writeFile(t, dir, "kalfa.yaml", config)
			writeFile(t, dir, tc.planFile, tc.plan)
			cfg, cfgPath, err := LoadConfig(dir, "kalfa.yaml")
			if err != nil {
				t.Fatal(err)
			}
			p, planPath, err := LoadPlan(dir, tc.planFile)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.NewReplacer("{CONFIG}", cfgPath, "{PLAN}", planPath).Replace(tc.want)
			got := RenderValidate(cfg, cfgPath, p, planPath)
			if got != want {
				t.Errorf("report differs\n--- got\n%s\n--- want\n%s", got, want)
			}
			if !strings.HasSuffix(got, "\nok\n") {
				t.Errorf("report does not end with \\nok\\n: %q", got)
			}
		})
	}
}

func TestSliceUTF16(t *testing.T) {
	t.Run("keeps a string of at most n units whole", func(t *testing.T) {
		if got := sliceUTF16("café 🚀", 7); got != "café 🚀" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("counts UTF-16 units, not bytes or runes", func(t *testing.T) {
		// é is one unit, 🚀 two: "é🚀x" is four units.
		if got := sliceUTF16("é🚀xyz", 4); got != "é🚀x" {
			t.Errorf("got %q, want %q", got, "é🚀x")
		}
	})
	t.Run("cuts a surrogate pair in half as JavaScript does", func(t *testing.T) {
		// "a🚀".slice(0, 2) is "a" and a lone high surrogate, which Node
		// writes as U+FFFD.
		if got := sliceUTF16("a🚀", 2); got != "a\uFFFD" {
			t.Errorf("got %q, want %q", got, "a\uFFFD")
		}
	})
}
