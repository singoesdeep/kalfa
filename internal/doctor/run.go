package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/singoesdeep/kalfa/internal/browser"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// erroredCheck is the entry guard and guardMany put in place of a check that
// failed unexpectedly.
func erroredCheck(id, label string, err error) Check {
	return Check{ID: id, Label: label, Status: StatusFail, Detail: "check errored: " + err.Error()}
}

// guard runs fn and turns its error into a `fail` check instead of letting
// it escape. This is what keeps one broken check from taking the rest of the
// report down with it. An error is the TypeScript's throw (ADR 0244).
func guard(id, label string, fn func() (Check, error)) Check {
	check, err := fn()
	if err != nil {
		return erroredCheck(id, label, err)
	}
	return check
}

// guardMany is guard, for checks that can emit more than one entry.
func guardMany(id, label string, fn func() ([]Check, error)) []Check {
	checks, err := fn()
	if err != nil {
		return []Check{erroredCheck(id, label, err)}
	}
	return checks
}

// probeOutcome is safeProbe's value: a result, or the probe's error in
// place of the TypeScript's rejection.
type probeOutcome struct {
	result ProbeResult
	err    error
}

// requiredProviders is the set of providers this config would call.
func requiredProviders(cfg config.Config) map[string]bool {
	set := map[string]bool{}
	set[cfg.Agents.Builder.Provider] = true
	if cfg.Agents.Reviewer != nil {
		set[cfg.Agents.Reviewer.Provider] = true
	}
	// plan, spec and replanning all call the planner; without an override it is claude.
	if cfg.Agents.Planner != nil {
		set[cfg.Agents.Planner.Provider] = true
	} else {
		set["claude"] = true
	}
	return set
}

// classifyProbe turns a probe into a check's status, detail and remedy.
// requiredSet is nil when the config could not be loaded.
func classifyProbe(id, label, n string, result ProbeResult, requiredSet map[string]bool) Check {
	check := Check{ID: id, Label: label}
	if result.Found && result.Version != "" {
		check.Status, check.Detail = StatusOK, result.Version
		return check
	}
	if result.Found && result.Error == "" {
		check.Status, check.Detail = StatusOK, "found on PATH"
		return check
	}

	detail := "not found on PATH"
	remedy := "install the " + n + " CLI and put it on PATH — see the Requirements section of the README"
	if result.Found {
		detail = result.Error
		remedy = "the binary is on PATH but did not answer a version probe; check the install"
	}

	known := requiredSet != nil
	required := known && requiredSet[n]
	if known && required {
		check.Status, check.Detail, check.Remedy = StatusFail, detail, remedy
		return check
	}
	// codex is optional: a claude reviewer works without it. Its absence is
	// only worth a line when something configured would actually call it.
	if n == "codex" && !required {
		check.Status = StatusSkip
		if known {
			check.Detail = "not configured — no agent uses codex (" + detail + ")"
		} else {
			check.Detail = detail + " — optional; only needed if an agent uses provider codex"
		}
		return check
	}
	if known && !required {
		check.Status, check.Detail, check.Remedy = StatusWarn, detail+" (not used by this config)", remedy
		return check
	}
	check.Status, check.Detail, check.Remedy = StatusWarn, detail, remedy
	return check
}

// versionAnswer is a version probe's outcome as capability.Detect reads one.
func versionAnswer(p probeOutcome) (string, error) {
	switch {
	case p.err != nil:
		return "", p.err
	case !p.result.Found:
		return "", errors.New("the CLI was not found")
	case p.result.Error != "":
		return "", errors.New(p.result.Error)
	}
	return p.result.Version, nil
}

// buildCapabilitiesCheck is what each configured agent can do. It is always
// ok: nothing here stops a run by itself, so a missing capability is only
// information. One the config asks for by name is explained in the detail.
// versions are the outcomes of the version probes, by CLI; they are not run
// again (ADR 0343).
func buildCapabilitiesCheck(ctx context.Context, cfg config.Config, versions map[string]probeOutcome, probe capability.Probe) Check {
	if probe == nil {
		probe = capability.ProbeCLI
	}
	all := capability.Detect(ctx, cfg, func(ctx context.Context, binary string, args ...string) (string, error) {
		if len(args) == 1 && args[0] == "--version" {
			if known, ok := versions[binary]; ok {
				return versionAnswer(known)
			}
		}
		return probe(ctx, binary, args...)
	})

	lines := []string{}
	missing := []string{}
	for _, agent := range all {
		parts := make([]string, len(agent.Results))
		for i, r := range agent.Results {
			parts[i] = r.Capability + " " + string(r.How)
			if !r.Available && contains(agent.Agent.Capabilities, r.Capability) {
				missing = append(missing, agent.Role+" "+r.Capability+": "+r.Detail)
			}
		}
		lines = append(lines, agent.Role+" ("+agent.Agent.Provider+"): "+strings.Join(parts, ", "))
	}
	detail := "what each configured agent can do"
	if len(missing) > 0 {
		detail = "the config asks for some that are not available\n" + strings.Join(missing, "\n")
	}
	return Check{ID: "capabilities", Label: "capabilities", Status: StatusOK, Detail: detail, Lines: lines}
}

func hasPrefixAny(list []string, prefix string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// buildConfigAgentsChecks reproduces, verbatim in wording, the advisory
// warnings `kalfa validate` emits.
func buildConfigAgentsChecks(cfg config.Config) []Check {
	findings := []Check{}
	builder := cfg.Agents.Builder

	if builder.Provider == "claude" && builder.PermissionMode == "acceptEdits" &&
		!hasPrefixAny(builder.AllowedTools, "Bash") {
		findings = append(findings, Check{
			ID:     "config-agents:permission-mode",
			Label:  "agents",
			Status: StatusWarn,
			Detail: "builder uses permission_mode acceptEdits, which auto-approves edits but NOT Bash.",
			Lines: []string{
				"Unattended, it will stop and ask for approval before it can run your tests, " +
					"and report that as a finished task.",
				"Use bypassPermissions, or list Bash in allowed_tools.",
			},
		})
	}

	if detail, lines, ok := SameVendorWarning(cfg); ok {
		findings = append(findings, Check{
			ID:     "config-agents:same-provider",
			Label:  "agents",
			Status: StatusWarn,
			Detail: detail,
			Lines:  lines,
		})
	}

	reviewer := cfg.Agents.Reviewer
	if reviewer != nil && reviewer.Provider == "claude" &&
		!(contains(reviewer.DisallowedTools, "Edit") && contains(reviewer.DisallowedTools, "Write")) {
		findings = append(findings, Check{
			ID:     "config-agents:reviewer-can-edit",
			Label:  "agents",
			Status: StatusWarn,
			Detail: "the claude reviewer is not denied Edit and Write.",
			Lines: []string{
				`A reviewer that can edit becomes a second builder and "fixes" what it should report.`,
				"Remove allowed_tools/disallowed_tools from the reviewer to get the read-only defaults, " +
					"or add Edit, Write, MultiEdit, NotebookEdit to disallowed_tools.",
			},
		})
	}

	if len(cfg.Gates) == 0 {
		findings = append(findings, Check{
			ID:     "config-agents:no-gates",
			Label:  "agents",
			Status: StatusWarn,
			Detail: "no gates configured.",
			Lines: []string{
				"Without machine checks, nothing verifies the work but the reviewer.",
				"Add at least a typecheck and tests.",
			},
		})
	}

	if len(findings) == 0 {
		return []Check{{ID: "config-agents", Label: "agents", Status: StatusOK, Detail: "no advisory warnings"}}
	}
	return findings
}

var npmLike = []string{"npm", "pnpm", "yarn", "bun"}

var scriptNamePattern = regexp.MustCompile(`^[A-Za-z0-9:._-]+$`)

// objectPrototypeKeys are the names `key in {}` finds on Object.prototype.
var objectPrototypeKeys = []string{
	"constructor", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable",
	"toLocaleString", "toString", "valueOf", "__proto__",
	"__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__",
}

// arrayPrototypeKeys are the names `key in []` finds on Array.prototype
// (Node 20 and later) before it reaches Object.prototype.
var arrayPrototypeKeys = []string{
	"length", "at", "concat", "copyWithin", "entries", "every", "fill", "filter",
	"find", "findIndex", "findLast", "findLastIndex", "flat", "flatMap", "forEach",
	"includes", "indexOf", "join", "keys", "lastIndexOf", "map", "pop", "push",
	"reduce", "reduceRight", "reverse", "shift", "slice", "some", "sort", "splice",
	"toReversed", "toSorted", "toSpliced", "unshift", "values", "with",
}

// jsIn is JavaScript's `key in value` for a JSON value in jsstr.Parse's
// form that is an object or an array. The `in` operator walks the
// prototype chain, so a script named `toString` counts as present.
// TODO(port): ADR 0245 — the TypeScript's `script in scripts` is ported
// with its prototype-chain lookups.
func jsIn(key string, value any) bool {
	switch v := value.(type) {
	case *jsstr.Object:
		if _, ok := v.Get(key); ok {
			return true
		}
	case []any:
		if contains(arrayPrototypeKeys, key) {
			return true
		}
		if n, err := strconv.Atoi(key); err == nil && n >= 0 && strconv.Itoa(n) == key && n < len(v) {
			return true
		}
	default:
		return false
	}
	return contains(objectPrototypeKeys, key)
}

// buildGateChecks is the static checks for a single gate: does its head
// token resolve, and — for npm-family runners — does the named script exist
// in package.json.
func buildGateChecks(gate config.Gate, cwd string) []Check {
	id := "gate:" + gate.Name
	label := "gate " + gate.Name

	if jsstr.Trim(gate.Run) == "" {
		return []Check{{ID: id, Label: label, Status: StatusWarn, Detail: "empty command"}}
	}

	token, ok := HeadToken(gate.Run)
	if !ok {
		return []Check{{
			ID:     id,
			Label:  label,
			Status: StatusWarn,
			Detail: "cannot determine the executable statically from `" + gate.Run + "`",
			Remedy: "nothing may be wrong — doctor cannot check this form",
		}}
	}

	checks := []Check{}
	if resolved, found := ResolveExecutable(token, cwd); found {
		checks = append(checks, Check{ID: id, Label: label, Status: StatusOK, Detail: resolved})
	} else if gate.Required {
		checks = append(checks, Check{
			ID:     id,
			Label:  label,
			Status: StatusFail,
			Detail: "`" + token + "` is not on PATH",
			Remedy: "install it, or fix the `run` command — an unrunnable required gate fails every attempt, " +
				"and the runner blames the builder for it and burns every retry",
		})
	} else {
		checks = append(checks, Check{
			ID:     id,
			Label:  label,
			Status: StatusWarn,
			Detail: "`" + token + "` is not on PATH",
			Remedy: "this gate is not required, so a run continues without it",
		})
	}

	if contains(npmLike, token) {
		parts := strings.FieldsFunc(jsstr.Trim(gate.Run), jsstr.IsSpace)
		if len(parts) > 2 && parts[1] == "run" && scriptNamePattern.MatchString(parts[2]) {
			script := parts[2]
			pkgPath := filepath.Join(cwd, "package.json")
			if _, err := os.Stat(pkgPath); err == nil {
				// A read or parse failure is pkg undefined: nothing to say.
				if data, err := os.ReadFile(pkgPath); err == nil {
					if pkg, err := jsstr.Parse(data); err == nil {
						// Only an object has a `.scripts`; anything else
						// (an array, null, a number) reads as undefined.
						var scripts any
						if obj, isObj := pkg.(*jsstr.Object); isObj {
							scripts, _ = obj.Get("scripts")
						}
						if !jsIn(script, scripts) {
							checks = append(checks, Check{
								ID:     id + ":script",
								Label:  label,
								Status: StatusWarn,
								Detail: `package.json has no script "` + script + `"`,
								Remedy: "add it, or point the gate at a command that exists",
							})
						}
					}
				}
			}
		}
	}

	return checks
}

func truthy(s *string) bool { return s != nil && *s != "" }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// buildStateCheck asks whether this build can read the run state sitting in
// this repository.
//
// Asked here because the alternative place to find out is `kalfa run
// --run-id`, and by then the answer costs money: a resume that cannot read
// its own state either refuses at the worst moment or, worse, starts over.
// Doctor is free and runs before the first token is spent.
func buildStateCheck(cwd string) (Check, error) {
	id := "state"
	label := "run state"
	path := filepath.Join(cwd, ".kalfa", "state.json")

	loaded, err := state.ReadStateFile(path)
	if err != nil {
		var stateErr *state.StateError
		if !errors.As(err, &stateErr) {
			return Check{}, err
		}
		msgLines := strings.Split(stateErr.Message, "\n")
		check := Check{
			ID:     id,
			Label:  label,
			Status: StatusFail,
			Detail: msgLines[0],
			Remedy: state.RemedyFor(stateErr.Problem),
		}
		if len(msgLines) > 1 {
			check.Lines = msgLines[1:]
		}
		return check, nil
	}

	if loaded == nil {
		return Check{ID: id, Label: label, Status: StatusSkip, Detail: "no previous run in this repository"}, nil
	}

	record := loaded.Record
	tasks := record.Tasks.Values()
	done := 0
	for _, t := range tasks {
		if t.Status == state.TaskDone {
			done++
		}
	}
	first := strconv.Itoa(done) + "/" + strconv.Itoa(len(tasks)) + " task(s) done"
	if truthy(record.FinishedAt) {
		first += ", run finished"
	} else {
		first += ", unfinished"
	}
	lines := []string{first}
	if !truthy(record.FinishedAt) {
		lines = append(lines, "resume it: kalfa run --run-id "+record.RunID)
	}
	if truthy(record.Worktree) {
		line := "worktree " + *record.Worktree
		if !exists(*record.Worktree) {
			line += " (gone — a resume recreates it from the branch)"
		}
		lines = append(lines, line)
	}

	if loaded.Migrated {
		return Check{
			ID:     id,
			Label:  label,
			Status: StatusWarn,
			Detail: "run " + record.RunID + " · schema v" + strconv.Itoa(loaded.DiskVersion) +
				", readable and will be migrated to v" + strconv.Itoa(state.StateSchemaVersion),
			Lines:  lines,
			Remedy: "nothing to do — the next run migrates it and keeps a timestamped backup",
		}, nil
	}
	return Check{
		ID:     id,
		Label:  label,
		Status: StatusOK,
		Detail: "run " + record.RunID + " · schema v" + strconv.Itoa(loaded.DiskVersion),
		Lines:  lines,
	}, nil
}

// buildIsolationCheck is where a run will work, and whether it can.
//
// In worktree mode the three things that go wrong are all cheap to find here
// and expensive to find at 3am: a git without `worktree`, a worktree root
// nested inside the repository (the user's own test runner then finds a
// second copy of every test), and a lockfile with no `setup` to install from
// it — a bare checkout on which every gate fails for every task.
func buildIsolationCheck(cwd string, cfg config.Config) (Check, error) {
	id := "isolation"
	label := "isolation"
	isolation := cfg.Isolation

	if isolation.Mode == "none" {
		return Check{
			ID:     id,
			Label:  label,
			Status: StatusOK,
			Detail: "none — runs in this checkout, on a branch it cuts here",
			Lines:  []string{"the checkout must be clean, and is switched to the run branch while it runs"},
		}, nil
	}

	if _, err := git.WorktreeList(cwd); err != nil {
		return Check{
			ID:     id,
			Label:  label,
			Status: StatusFail,
			Detail: "`git worktree` does not work here: " + err.Error(),
			Remedy: "upgrade git, or set isolation.mode: none to run in this checkout",
		}, nil
	}

	root := runner.WorktreeRoot(cwd, isolation)
	setup := "(none)"
	if len(isolation.Setup) > 0 {
		setup = strings.Join(isolation.Setup, " && ")
	}
	keep := "no — removed after the run, branch kept"
	if isolation.Keep {
		keep = "yes"
	}
	parallel := "1 — one task at a time"
	if cfg.Policy.Parallel > 1 {
		parallel = "up to " + strconv.Itoa(cfg.Policy.Parallel) + " tasks at once, each in a worktree under " +
			filepath.Join(root, "<run-id>.tasks")
		if len(isolation.Setup) > 0 {
			parallel += " — setup runs in every one"
		}
	}
	lines := []string{
		"worktrees " + filepath.Join(root, "<run-id>"),
		"setup     " + setup,
		"keep      " + keep,
		"parallel  " + parallel,
	}

	inside, err := runner.IsInside(cwd, root)
	if err != nil {
		return Check{}, err
	}
	if inside {
		return Check{
			ID:     id,
			Label:  label,
			Status: StatusWarn,
			Detail: "worktree · the worktree root is inside the repository",
			Lines:  lines,
			Remedy: "point isolation.dir outside the repository — your own test runner, type checker and " +
				"linter would otherwise discover a second copy of the project",
		}, nil
	}

	suggested := runner.DetectSetup(cwd)
	if len(isolation.Setup) == 0 && len(suggested) > 0 {
		return Check{
			ID:     id,
			Label:  label,
			Status: StatusWarn,
			Detail: "worktree · isolation.setup is empty but this project has a lockfile",
			Lines:  lines,
			Remedy: "add `setup: [\"" + suggested[0] + "\"]` under isolation — a worktree has no installed " +
				"dependencies, so gates that need them fail on every attempt",
		}, nil
	}

	return Check{ID: id, Label: label, Status: StatusOK, Detail: "worktree · your checkout is never touched", Lines: lines}, nil
}

func agentLine(prefix string, agent config.Agent) string {
	line := prefix + agent.Provider
	if agent.Model != nil && *agent.Model != "" {
		line += " (" + *agent.Model + ")"
	}
	return line
}

// snapCommand matches the command `kalfa snap` in a gate's `run`. The quote
// after kalfa closes that of a quoted path: "C:\Program Files\kalfa.exe" snap.
var snapCommand = regexp.MustCompile("(?:^|[\\s\"'`/\\\\;&|(])kalfa(?:\\.exe)?[\"']?\\s+snap(?:$|[\\s\"'`;&|()<>])")

// usesSnap reports whether a gate's command calls `kalfa snap` itself. A
// package.json script it runs is not looked into.
func usesSnap(run string) bool {
	return snapCommand.MatchString(run)
}

// buildBrowserCheck says which browser `kalfa snap` would use. Having none is
// a failure only when one of gates calls `kalfa snap`, required or not. The
// browser is looked up, never started.
func buildBrowserCheck(gates []config.Gate, find func() (browser.Browser, error)) Check {
	const id, label = "browser", "browser"
	if find == nil {
		find = browser.Finder{}.Find
	}
	found, err := find()
	if err == nil {
		return Check{ID: id, Label: label, Status: StatusOK, Detail: found.Name + "  " + found.Path}
	}

	const install = "install Chrome, Edge, Chromium or Brave, or set " + browser.EnvVar + " to the path of one"
	var names []string
	for _, gate := range gates {
		if usesSnap(gate.Run) {
			names = append(names, gate.Name)
		}
	}
	if len(names) == 0 {
		return Check{
			ID:     id,
			Label:  label,
			Status: StatusWarn,
			Detail: err.Error(),
			Remedy: install + " — only screenshots with `kalfa snap` need it",
		}
	}
	return Check{
		ID:     id,
		Label:  label,
		Status: StatusFail,
		Detail: err.Error(),
		Lines:  []string{"gates that use `kalfa snap`: " + strings.Join(names, ", ")},
		Remedy: install + " — these gates cannot take their screenshots without it",
	}
}

// RunDoctor is runDoctor: the full doctor report, an ordered list of checks
// a human or a first run would want answered before trusting the repository
// to `kalfa run` unattended. A check that fails unexpectedly becomes a `fail`
// entry instead of aborting the rest of the report. The returned error is
// the one escape the TypeScript has: an error from loading the config that
// is not a *config.ConfigError (ADR 0244). ctx is passed to the probes.
func RunDoctor(ctx context.Context, opts DoctorOptions) (DoctorReport, error) {
	cwd := opts.Cwd
	probeFn := opts.Probe
	if probeFn == nil {
		probeFn = func(ctx context.Context, binary string) (ProbeResult, error) {
			return ProbeCli(ctx, binary), nil
		}
	}

	var configValue config.Config
	var configCheck Check
	{
		cfg, path, err := config.LoadConfig(cwd, opts.ConfigPath)
		if err != nil {
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				return DoctorReport{}, err
			}
			remedy := "fix the fields listed above"
			if !exists(cfgErr.Path) {
				remedy = "run `kalfa init` to write a starter kalfa.yaml"
			}
			configCheck = Check{ID: "config", Label: "config", Status: StatusFail, Detail: cfgErr.Message, Remedy: remedy}
		} else {
			configValue = cfg
			lines := []string{agentLine("builder   ", cfg.Agents.Builder)}
			if cfg.Agents.Reviewer != nil {
				lines = append(lines, agentLine("reviewer  ", *cfg.Agents.Reviewer))
			} else {
				lines = append(lines, "reviewer  (none — review disabled)")
			}
			plannerProvider, plannerModel := "claude", "default"
			if planner := cfg.Agents.Planner; planner != nil {
				plannerProvider = planner.Provider
				if planner.Model != nil {
					plannerModel = *planner.Model
				}
			}
			lines = append(lines, "planner   "+plannerProvider+" ("+plannerModel+")")
			names := make([]string, len(cfg.Gates))
			for i, g := range cfg.Gates {
				names[i] = g.Name
			}
			gates := strings.Join(names, ", ")
			if gates == "" {
				gates = "(none)"
			}
			lines = append(lines, "gates     "+gates)
			configCheck = Check{ID: "config", Label: "config", Status: StatusOK, Detail: path, Lines: lines}
		}
	}
	configOK := configCheck.Status == StatusOK

	var requiredSet map[string]bool
	if configOK {
		requiredSet = requiredProviders(configValue)
	}

	// Both probes run at once, each into its own slot, so the report order
	// does not depend on which answers first.
	var claudeProbe, codexProbe probeOutcome
	var wg sync.WaitGroup
	for _, p := range []struct {
		binary string
		slot   *probeOutcome
	}{{"claude", &claudeProbe}, {"codex", &codexProbe}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := probeFn(ctx, p.binary)
			*p.slot = probeOutcome{result: r, err: err}
		}()
	}
	wg.Wait()

	gitRepoCheck := guard("git-repo", "git repo", func() (Check, error) {
		if git.IsRepo(cwd) {
			return Check{ID: "git-repo", Label: "git repo", Status: StatusOK, Detail: resolve(cwd, ".")}, nil
		}
		return Check{
			ID:     "git-repo",
			Label:  "git repo",
			Status: StatusFail,
			Detail: "not a git repository",
			Remedy: "run `git init` and make an initial commit — kalfa relies on git for commits, stashing and rollback",
		}, nil
	})

	gitCommitsCheck := guard("git-commits", "commits", func() (Check, error) {
		if gitRepoCheck.Status == StatusFail {
			return Check{ID: "git-commits", Label: "commits", Status: StatusSkip, Detail: "not a git repository"}, nil
		}
		if !git.HasCommits(cwd) {
			return Check{
				ID:     "git-commits",
				Label:  "commits",
				Status: StatusFail,
				Detail: "no commits yet",
				Remedy: "make an initial commit — kalfa commits each task on top of an existing history",
			}, nil
		}
		detail := ""
		if sha, err := git.HeadSha(cwd); err == nil {
			if branch, err := git.CurrentBranch(cwd); err == nil {
				detail = jsstr.Slice(sha, 0, 8) + " on " + branch
			}
		}
		return Check{ID: "git-commits", Label: "commits", Status: StatusOK, Detail: detail}, nil
	})

	gitCleanCheck := guard("git-clean", "clean tree", func() (Check, error) {
		if gitRepoCheck.Status == StatusFail {
			return Check{ID: "git-clean", Label: "clean tree", Status: StatusSkip, Detail: "not a git repository"}, nil
		}
		if gitCommitsCheck.Status == StatusFail {
			return Check{ID: "git-clean", Label: "clean tree", Status: StatusSkip, Detail: "no commits yet"}, nil
		}
		// Kalfa's own state directory never counts against the user. It
		// holds run state and the operator's redirected logs, and reporting
		// those as "commit or stash first" sends someone to fix a problem
		// they do not have.
		optionalLocks := false
		entries, err := git.StatusEntries(cwd, &optionalLocks)
		if err != nil {
			var gitErr *git.GitError
			if errors.As(err, &gitErr) {
				return Check{ID: "git-clean", Label: "clean tree", Status: StatusFail, Detail: gitErr.Error()}, nil
			}
			return Check{}, err
		}
		lines := []string{}
		for _, entry := range entries {
			if !state.IsStateEntry(entry.Path, entry.OrigPath, state.StateDir) {
				lines = append(lines, git.FormatStatusLine(entry))
			}
		}
		if len(lines) == 0 {
			return Check{ID: "git-clean", Label: "clean tree", Status: StatusOK, Detail: "clean"}, nil
		}
		n := len(lines)
		plural := "s"
		if n == 1 {
			plural = ""
		}
		shown := lines
		if len(shown) > 10 {
			shown = shown[:10]
		}
		// A worktree run starts from HEAD, so uncommitted work cannot be
		// mixed up with the run's — but it is also invisible to the agents,
		// which is worth knowing before a night spent without that SPEC.md
		// edit.
		if configOK && configValue.Isolation.Mode == "worktree" {
			return Check{
				ID:     "git-clean",
				Label:  "clean tree",
				Status: StatusWarn,
				Detail: strconv.Itoa(n) + " uncommitted change" + plural + " — NOT part of a worktree run",
				Lines:  shown,
				Remedy: "commit anything the agents should see; the run starts from HEAD",
			}, nil
		}
		return Check{
			ID:     "git-clean",
			Label:  "clean tree",
			Status: StatusFail,
			Detail: strconv.Itoa(n) + " uncommitted change" + plural,
			Lines:  shown,
			Remedy: "commit or stash first, so kalfa can tell its own work from yours",
		}, nil
	})

	cliClaudeCheck := guard("cli-claude", "claude CLI", func() (Check, error) {
		if claudeProbe.err != nil {
			return Check{}, claudeProbe.err
		}
		return classifyProbe("cli-claude", "claude CLI", "claude", claudeProbe.result, requiredSet), nil
	})

	cliCodexCheck := guard("cli-codex", "codex CLI", func() (Check, error) {
		if codexProbe.err != nil {
			return Check{}, codexProbe.err
		}
		return classifyProbe("cli-codex", "codex CLI", "codex", codexProbe.result, requiredSet), nil
	})

	capabilitiesCheck := Check{ID: "capabilities", Label: "capabilities", Status: StatusSkip, Detail: "config could not be loaded"}
	if configOK {
		capabilitiesCheck = buildCapabilitiesCheck(ctx, configValue,
			map[string]probeOutcome{"claude": claudeProbe, "codex": codexProbe}, opts.CapabilityProbe)
	}

	// Without a config there are no gates to need the browser.
	browserCheck := guard("browser", "browser", func() (Check, error) {
		return buildBrowserCheck(configValue.Gates, opts.FindBrowser), nil
	})

	var configAgentsChecks []Check
	if !configOK {
		configAgentsChecks = []Check{{ID: "config-agents", Label: "agents", Status: StatusSkip, Detail: "config could not be loaded"}}
	} else {
		configAgentsChecks = guardMany("config-agents", "agents", func() ([]Check, error) {
			return buildConfigAgentsChecks(configValue), nil
		})
	}

	var planValue plan.Plan
	planCheck := guard("plan", "plan", func() (Check, error) {
		planPath := opts.PlanPath
		if planPath == "" {
			planPath = "kalfa.plan.json"
		}
		p, path, err := config.LoadPlan(cwd, planPath)
		if err != nil {
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				return Check{}, err
			}
			remedy := "fix the fields listed above"
			if !exists(cfgErr.Path) {
				remedy = "run `kalfa plan` to generate one, or `kalfa init` for a template"
			}
			return Check{ID: "plan", Label: "plan", Status: StatusFail, Detail: cfgErr.Message, Remedy: remedy}, nil
		}
		planValue = p
		n := len(p.Tasks)
		plural := "s"
		if n == 1 {
			plural = ""
		}
		return Check{
			ID:     "plan",
			Label:  "plan",
			Status: StatusOK,
			Detail: path,
			Lines:  []string{strconv.Itoa(n) + " task" + plural, jsstr.Slice(p.Goal, 0, 100)},
		}, nil
	})

	var planGatesChecks []Check
	if !configOK || planCheck.Status != StatusOK {
		detail := "plan could not be loaded"
		if !configOK {
			detail = "config could not be loaded"
		}
		planGatesChecks = []Check{{ID: "plan-gates", Label: "plan gates", Status: StatusSkip, Detail: detail}}
	} else {
		planGatesChecks = guardMany("plan-gates", "plan gates", func() ([]Check, error) {
			gateNames := map[string]bool{}
			for _, g := range configValue.Gates {
				gateNames[g.Name] = true
			}
			offenses := []Check{}
			for _, task := range planValue.Tasks {
				for _, name := range task.Gates {
					if !gateNames[name] {
						offenses = append(offenses, Check{
							ID:     "plan-gates:" + task.ID + ":" + name,
							Label:  "plan gates",
							Status: StatusFail,
							Detail: "task " + task.ID + ` names gate "` + name + `", which is not in the config`,
							Remedy: "add the gate to kalfa.yaml or remove it from the task — gatesForTask silently drops " +
								"unknown names, so this task would run with no machine verification at all",
						})
					}
				}
			}
			if len(offenses) == 0 {
				return []Check{{ID: "plan-gates", Label: "plan gates", Status: StatusOK, Detail: "all task gate references resolve"}}, nil
			}
			return offenses, nil
		})
	}

	var gateChecks []Check
	if !configOK {
		gateChecks = []Check{{ID: "gates", Label: "gates", Status: StatusSkip, Detail: "config could not be loaded"}}
	} else {
		for _, gate := range configValue.Gates {
			gateChecks = append(gateChecks, guardMany("gate:"+gate.Name, "gate "+gate.Name, func() ([]Check, error) {
				return buildGateChecks(gate, cwd), nil
			})...)
		}
	}

	var isolationCheck Check
	if !configOK || gitRepoCheck.Status == StatusFail {
		detail := "not a git repository"
		if !configOK {
			detail = "config could not be loaded"
		}
		isolationCheck = Check{ID: "isolation", Label: "isolation", Status: StatusSkip, Detail: detail}
	} else {
		isolationCheck = guard("isolation", "isolation", func() (Check, error) {
			return buildIsolationCheck(cwd, configValue)
		})
	}

	checks := []Check{gitRepoCheck, gitCommitsCheck, gitCleanCheck, cliClaudeCheck, cliCodexCheck, configCheck, capabilitiesCheck, browserCheck}
	checks = append(checks, configAgentsChecks...)
	checks = append(checks, planCheck)
	checks = append(checks, planGatesChecks...)
	checks = append(checks, gateChecks...)
	checks = append(checks, isolationCheck)
	checks = append(checks, guard("state", "run state", func() (Check, error) { return buildStateCheck(cwd) }))

	var counts Counts
	for _, check := range checks {
		switch check.Status {
		case StatusOK:
			counts.OK++
		case StatusWarn:
			counts.Warn++
		case StatusFail:
			counts.Fail++
		case StatusSkip:
			counts.Skip++
		}
	}

	return DoctorReport{OK: counts.Fail == 0, Checks: checks, Counts: counts}, nil
}
