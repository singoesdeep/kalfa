package panel_test

// The port of tests/panel-commands.test.ts. It lives in package panel_test
// so that internal/panel never imports internal/cli outside a test: the CLI
// tree and the parse-only seam come from cli.CommandTree and cli.ParseOnly
// (ADR 0277).

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/cli"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/panel"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// entryFor is the catalog entry for a command's words: `queue add` is
// queue-add, a one-word command is its id.
func entryFor(name string) *panel.CatalogCommand {
	for i := range panel.Catalog {
		if strings.Join(panel.Catalog[i].Words(), " ") == name {
			return &panel.Catalog[i]
		}
	}
	return nil
}

func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "undefined"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return validation.FormatNumber(x)
	}
	return fmt.Sprint(v)
}

// catalogGaps is everything in the CLI tree that the catalog does not
// account for, and everything in the catalog the tree does not have.
func catalogGaps(leaves []cli.CommandInfo) []string {
	gaps := []string{}
	find := func(name string) *cli.CommandInfo {
		for i := range leaves {
			if strings.Join(leaves[i].Path, " ") == name {
				return &leaves[i]
			}
		}
		return nil
	}
	hasLong := func(cmd *cli.CommandInfo, flag string) bool {
		for _, o := range cmd.Options {
			if o.Long == flag {
				return true
			}
		}
		return false
	}
	for i := range leaves {
		cmd := &leaves[i]
		name := strings.Join(cmd.Path, " ")
		entry := entryFor(name)
		wholeExcluded := false
		for _, e := range panel.Excluded {
			if e.Command == name && e.Flag == "" {
				wholeExcluded = true
			}
		}
		if wholeExcluded {
			if entry != nil {
				gaps = append(gaps, name+" is both excluded and catalogued")
			}
			continue
		}
		if entry == nil {
			gaps = append(gaps, "command "+name+" has no catalog entry")
			continue
		}
		for _, opt := range cmd.Options {
			flag := opt.Long
			if flag == "" {
				flag = opt.Flags
			}
			excluded := false
			for _, e := range panel.Excluded {
				if e.Command == name && e.Flag == flag {
					excluded = true
				}
			}
			var catalogued *panel.CatalogOption
			for j := range entry.Options {
				if entry.Options[j].Flag == flag {
					catalogued = &entry.Options[j]
					break
				}
			}
			if !excluded && catalogued == nil {
				gaps = append(gaps, name+" "+flag+" has no catalog entry")
			}
			if excluded && catalogued != nil {
				gaps = append(gaps, name+" "+flag+" is both excluded and catalogued")
			}
			if catalogued == nil {
				continue
			}
			if (catalogued.Kind == panel.KindBoolean) == opt.TakesValue {
				gaps = append(gaps, name+" "+flag+" has the wrong kind")
			}
			if catalogued.Help != opt.Description {
				gaps = append(gaps, name+" "+flag+" help differs from the CLI")
			}
			if !opt.Negate && opt.Default != nil && jsString(catalogued.Default) != *opt.Default {
				gaps = append(gaps, name+" "+flag+" default differs from the CLI")
			}
		}
		for _, option := range entry.Options {
			if !hasLong(cmd, option.Flag) {
				gaps = append(gaps, name+" "+option.Flag+" is not in the CLI")
			}
		}
		args := cmd.Arguments
		if len(args) > 1 {
			gaps = append(gaps, fmt.Sprintf("%s takes %d arguments; the catalog knows one", name, len(args)))
		}
		if (len(args) > 0) != (entry.Argument != nil) {
			gaps = append(gaps, name+" argument differs from the CLI")
		}
		if len(args) > 0 && entry.Argument != nil && args[0].Required != entry.Argument.Required {
			gaps = append(gaps, name+" argument required-ness differs from the CLI")
		}
	}
	for _, entry := range panel.Catalog {
		if find(strings.Join(entry.Words(), " ")) == nil {
			gaps = append(gaps, "catalog command "+entry.ID+" is not in the CLI")
		}
	}
	for _, e := range panel.Excluded {
		cmd := find(e.Command)
		if cmd == nil {
			gaps = append(gaps, "excluded command "+e.Command+" is not in the CLI")
		} else if e.Flag != "" && !hasLong(cmd, e.Flag) {
			gaps = append(gaps, "excluded "+e.Command+" "+e.Flag+" is not in the CLI")
		}
	}
	return gaps
}

func sorted(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func optionByID(c *panel.CatalogCommand, id string) *panel.CatalogOption {
	for i := range c.Options {
		if c.Options[i].ID == id {
			return &c.Options[i]
		}
	}
	return nil
}

type obj = map[string]any

// rejects asserts that BuildArgv refuses values with an *ArgvError of this
// code and exactly the TypeScript's message.
func rejects(t *testing.T, command string, values any, code, message string) {
	t.Helper()
	argv, err := panel.BuildArgv(command, values)
	var argvErr *panel.ArgvError
	if !errors.As(err, &argvErr) {
		t.Fatalf("BuildArgv(%q, %#v) = %#v, %v; want an ArgvError", command, values, argv, err)
	}
	if argvErr.Code != code || argvErr.Message != message {
		t.Fatalf("BuildArgv(%q, %#v): got %s %q, want %s %q", command, values, argvErr.Code, argvErr.Message, code, message)
	}
}

func builds(t *testing.T, command string, values any, want ...string) {
	t.Helper()
	argv, err := panel.BuildArgv(command, values)
	if err != nil {
		t.Fatalf("BuildArgv(%q, %#v): %v", command, values, err)
	}
	equal(t, argv, want)
}

func parsed(t *testing.T, body string) any {
	t.Helper()
	v, err := jsstr.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCommandCatalog(t *testing.T) {
	t.Run("covers every command and option of the real commander program", func(t *testing.T) {
		equal(t, catalogGaps(cli.CommandTree()), []string{})
	})

	t.Run("fails the walk when the CLI grows a command or option the catalog lacks", func(t *testing.T) {
		tree := cli.CommandTree()
		tree = append(tree, cli.CommandInfo{Path: []string{"shiny"}})
		found := false
		for i := range tree {
			if strings.Join(tree[i].Path, " ") == "validate" {
				tree[i].Options = append(tree[i].Options, cli.OptionInfo{Flags: "--strict", Long: "--strict", Description: "be strict"})
				found = true
			}
		}
		if !found {
			t.Fatal("no validate command in the tree")
		}
		equal(t, sorted(catalogGaps(tree)), []string{"command shiny has no catalog entry", "validate --strict has no catalog entry"})
	})

	t.Run("accounts for every deliberate panel exclusion with a reason", func(t *testing.T) {
		var names []string
		for _, e := range panel.Excluded {
			name := e.Command
			if e.Flag != "" {
				name += " " + e.Flag
			}
			names = append(names, name)
		}
		equal(t, sorted(names), sorted([]string{
			"audit", "auto --jsonl", "gc", "panel", "queue list", "queue remove", "queue skip", "run --jsonl", "service install", "service status", "service uninstall", "snap", "status --interval", "status --watch",
		}))
		for _, e := range panel.Excluded {
			if jsstr.Len(e.Reason) <= 10 {
				t.Errorf("%s %s: reason %q is too short", e.Command, e.Flag, e.Reason)
			}
		}
	})

	t.Run("lists the commands the spec names, and marks the mutating ones", func(t *testing.T) {
		var ids, mutating []string
		for _, c := range panel.Catalog {
			ids = append(ids, c.ID)
			if c.Mutating {
				mutating = append(mutating, c.ID)
			}
		}
		equal(t, sorted(ids), sorted([]string{
			"auto", "contract", "doctor", "followup", "init", "plan", "queue-add", "run", "spec", "status", "stop", "validate",
		}))
		equal(t, sorted(mutating), sorted([]string{"auto", "followup", "init", "plan", "queue-add", "run", "spec"}))
		run := panel.FindCommand("run")
		flags := map[string]bool{}
		for _, o := range run.Options {
			flags[o.Flag] = true
		}
		for _, f := range []string{"--dry-run", "--run-id", "--new", "--force", "--verbose", "--no-artifacts"} {
			if !flags[f] {
				t.Errorf("run has no %s", f)
			}
		}
	})

	t.Run("offers the goal queue: auto --queue and --max-goals, and a dangerous queue-add on the queue add subcommand", func(t *testing.T) {
		auto := panel.FindCommand("auto")
		queue := optionByID(auto, "queue")
		if queue == nil || queue.Flag != "--queue" || queue.Kind != panel.KindBoolean || !reflect.DeepEqual(queue.Conflicts, []string{"plan"}) {
			t.Fatalf("auto queue option: %#v", queue)
		}
		maxGoals := optionByID(auto, "maxGoals")
		if maxGoals == nil || maxGoals.Flag != "--max-goals" || maxGoals.Kind != panel.KindNumber || maxGoals.Min == nil || *maxGoals.Min != 1 {
			t.Fatalf("auto maxGoals option: %#v", maxGoals)
		}
		resume := optionByID(auto, "resume")
		hasMaxGoals := false
		for _, c := range resume.Conflicts {
			hasMaxGoals = hasMaxGoals || c == "maxGoals"
		}
		if !hasMaxGoals {
			t.Fatalf("resume conflicts: %v", resume.Conflicts)
		}
		add := panel.FindCommand("queue-add")
		equal(t, add.Path, []string{"queue", "add"})
		if !add.Mutating || add.Dangerous == nil || !add.Dangerous.Always {
			t.Fatalf("queue-add: mutating %v, dangerous %#v", add.Mutating, add.Dangerous)
		}
		if add.Argument == nil || add.Argument.ID != "goal" || !add.Argument.Required {
			t.Fatalf("queue-add argument: %#v", add.Argument)
		}
		var opts [][3]string
		for _, o := range add.Options {
			opts = append(opts, [3]string{o.ID, o.Flag, string(o.Kind)})
		}
		equal(t, opts, [][3]string{{"spec", "--spec", "string"}})
		if panel.FindCommand("queue") != nil {
			t.Fatal("queue is in the catalog")
		}
		if entryFor("queue add") != add {
			t.Fatal("queue add does not map to queue-add")
		}
	})

	t.Run("maps the queue add subcommand to queue-add in the walk, and reports a queue subcommand the catalog lacks", func(t *testing.T) {
		tree := append(cli.CommandTree(), cli.CommandInfo{Path: []string{"queue", "clear"}})
		equal(t, catalogGaps(tree), []string{"command queue clear has no catalog entry"})
	})
}

func TestBuildArgv(t *testing.T) {
	t.Run("rejects unknown and excluded commands", func(t *testing.T) {
		rejects(t, "rm", obj{}, "unknown_command", "unknown command: rm")
		rejects(t, "panel", obj{}, "unknown_command", "unknown command: panel")
	})

	t.Run("rejects an unknown option, including an excluded one", func(t *testing.T) {
		rejects(t, "validate", obj{"yolo": true}, "unknown_option", "validate has no option yolo")
		rejects(t, "run", obj{"jsonl": true}, "unknown_option", "run has no option jsonl")
		rejects(t, "auto", obj{"jsonl": true}, "unknown_option", "auto has no option jsonl")
		rejects(t, "status", obj{"watch": true}, "unknown_option", "status has no option watch")
		// The first unknown key in JavaScript's enumeration order is named.
		rejects(t, "validate", parsed(t, `{"zeta":1,"alpha":2}`), "unknown_option", "validate has no option zeta")
	})

	t.Run("rejects values of the wrong type", func(t *testing.T) {
		rejects(t, "run", obj{"dryRun": "yes"}, "invalid_value", "run --dry-run must be true or false")
		rejects(t, "validate", obj{"plan": 42.0}, "invalid_value", "validate --plan must be a string")
		rejects(t, "spec", obj{"goal": "g", "questions": "3"}, "invalid_value", "spec --questions must be a whole number")
		rejects(t, "spec", obj{"goal": "g", "questions": 2.5}, "invalid_value", "spec --questions must be a whole number")
		rejects(t, "spec", obj{"goal": 7.0}, "invalid_value", "spec goal must be a string")
		rejects(t, "validate", []any{"--plan", "x"}, "invalid_value", "values must be an object")
		rejects(t, "validate", parsed(t, `["--plan","x"]`), "invalid_value", "values must be an object")
		rejects(t, "spec", parsed(t, `{"goal":"g","questions":2.5}`), "invalid_value", "spec --questions must be a whole number")
	})

	t.Run("rejects numbers out of range", func(t *testing.T) {
		rejects(t, "spec", obj{"goal": "g", "questions": 0.0}, "invalid_value", "spec --questions must be between 1 and 20")
		rejects(t, "plan", obj{"questions": 1000.0}, "invalid_value", "plan --questions must be between 1 and 20")
		rejects(t, "plan", parsed(t, `{"questions":1000}`), "invalid_value", "plan --questions must be between 1 and 20")
	})

	t.Run("accepts fractional autopilot cost and enforces the CLI resume conflicts", func(t *testing.T) {
		builds(t, "auto", obj{"maxRounds": 0.0, "fixSeverity": "minor", "maxCost": 1.25},
			"auto", "--max-rounds", "0", "--fix-severity", "minor", "--max-cost", "1.25")
		builds(t, "auto", parsed(t, `{"maxRounds":0,"fixSeverity":"minor","maxCost":1.250}`),
			"auto", "--max-rounds", "0", "--fix-severity", "minor", "--max-cost", "1.25")
		for _, c := range []struct {
			maxCost any
			message string
		}{
			{-1.0, "auto --max-cost must be between 0 and ∞"},
			{math.Inf(1), "auto --max-cost must be a finite number"},
			{math.NaN(), "auto --max-cost must be a finite number"},
			{"1.25", "auto --max-cost must be a finite number"},
		} {
			rejects(t, "auto", obj{"maxCost": c.maxCost}, "invalid_value", c.message)
		}
		// JSON.parse reads 1e999 as Infinity.
		rejects(t, "auto", parsed(t, `{"maxCost":1e999}`), "invalid_value", "auto --max-cost must be a finite number")
		for _, c := range []struct {
			maxRounds any
			message   string
		}{
			{-1.0, "auto --max-rounds must be between 0 and 9007199254740991"},
			{0.5, "auto --max-rounds must be a whole number"},
			{float64(1<<53 - 1 + 1), "auto --max-rounds must be between 0 and 9007199254740991"},
		} {
			rejects(t, "auto", obj{"maxRounds": c.maxRounds}, "invalid_value", c.message)
		}
		for _, c := range []struct {
			options obj
			message string
		}{
			{obj{"plan": "plan.json"}, "auto --resume cannot be used with --plan"},
			{obj{"maxRounds": 0.0}, "auto --resume cannot be used with --max-rounds"},
			{obj{"fixSeverity": "minor"}, "auto --resume cannot be used with --fix-severity"},
			{obj{"maxCost": 0.0}, "auto --resume cannot be used with --max-cost"},
		} {
			values := obj{"resume": true}
			for k, v := range c.options {
				values[k] = v
			}
			rejects(t, "auto", values, "invalid_value", c.message)
		}
	})

	t.Run("rejects a string value starting with '-', so a value can never become a flag", func(t *testing.T) {
		rejects(t, "validate", obj{"plan": "--force"}, "invalid_value", "validate --plan must not start with '-' (it would be read as a flag)")
		rejects(t, "run", obj{"runId": "-x"}, "invalid_value", "run --run-id must not start with '-' (it would be read as a flag)")
	})

	t.Run("requires the spec goal, and passes any goal as one element after --", func(t *testing.T) {
		rejects(t, "spec", obj{}, "invalid_value", "spec needs a goal")
		builds(t, "spec", obj{"goal": `--force; rm -rf / && echo "hi"`, "noInterview": true},
			"spec", "--no-interview", "--", `--force; rm -rf / && echo "hi"`)
		builds(t, "plan", obj{}, "plan")
	})

	t.Run("builds flags from typed values and leaves out what was not given", func(t *testing.T) {
		builds(t, "contract", nil, "contract")
		builds(t, "run", obj{"dryRun": true, "force": false, "plan": "p.json", "runId": "", "config": nil, "noArtifacts": true},
			"run", "--plan", "p.json", "--dry-run", "--no-artifacts")
		builds(t, "run", parsed(t, `{"dryRun":true,"force":false,"plan":"p.json","runId":"","config":null,"noArtifacts":true}`),
			"run", "--plan", "p.json", "--dry-run", "--no-artifacts")
		builds(t, "plan", obj{"questions": 3.0, "goal": "make it"}, "plan", "--questions", "3", "--", "make it")
	})

	t.Run("builds queue add argv from the queue-add entry, the goal after --", func(t *testing.T) {
		builds(t, "queue-add", obj{"goal": "Add a dark theme"}, "queue", "add", "--", "Add a dark theme")
		builds(t, "queue-add", obj{"goal": "--force me", "spec": "docs/THEME.md"},
			"queue", "add", "--spec", "docs/THEME.md", "--", "--force me")
		rejects(t, "queue-add", obj{}, "invalid_value", "queue-add needs a goal")
		rejects(t, "queue-add", obj{"goal": "g", "spec": "--json"}, "invalid_value", "queue-add --spec must not start with '-' (it would be read as a flag)")
		rejects(t, "queue-add", obj{"goal": "g", "json": true}, "unknown_option", "queue-add has no option json")
		rejects(t, "queue", obj{"goal": "g"}, "unknown_command", "unknown command: queue")
		rejects(t, "queue-list", obj{}, "unknown_command", "unknown command: queue-list")
		// The catalog's own path is never appended to.
		equal(t, panel.FindCommand("queue-add").Path, []string{"queue", "add"})
	})

	t.Run("builds auto --queue argv and enforces its conflicts and the --max-goals bounds", func(t *testing.T) {
		builds(t, "auto", obj{"queue": true, "maxGoals": 2.0, "maxCost": 5.0},
			"auto", "--max-cost", "5", "--queue", "--max-goals", "2")
		rejects(t, "auto", obj{"queue": true, "plan": "p.json"}, "invalid_value", "auto --queue cannot be used with --plan")
		rejects(t, "auto", obj{"resume": true, "maxGoals": 1.0}, "invalid_value", "auto --resume cannot be used with --max-goals")
		for _, c := range []struct {
			maxGoals any
			message  string
		}{
			{0.0, "auto --max-goals must be between 1 and 9007199254740991"},
			{-1.0, "auto --max-goals must be between 1 and 9007199254740991"},
			{1.5, "auto --max-goals must be a whole number"},
			{"2", "auto --max-goals must be a whole number"},
		} {
			rejects(t, "auto", obj{"queue": true, "maxGoals": c.maxGoals}, "invalid_value", c.message)
		}
	})

	t.Run("knows which invocations are dangerous", func(t *testing.T) {
		for _, c := range []struct {
			command string
			values  any
			want    bool
		}{
			{"run", obj{}, true},
			{"run", obj{"dryRun": true}, false},
			{"run", obj{"dryRun": true, "force": true}, true},
			{"run", obj{"dryRun": true, "new": true}, true},
			{"stop", obj{}, true},
			{"auto", obj{}, true},
			{"auto", obj{"resume": true}, true},
			{"auto", obj{"queue": true}, true},
			{"queue-add", obj{"goal": "g"}, true},
			{"init", obj{"force": true}, true},
			{"followup", obj{"force": true}, true},
			{"init", obj{}, false},
			{"contract", obj{}, false},
			{"run", parsed(t, `{"dryRun":true}`), false},
			{"run", nil, true},
			{"nope", obj{}, false},
		} {
			if got := panel.IsDangerous(c.command, c.values); got != c.want {
				t.Errorf("IsDangerous(%q, %#v) = %v, want %v", c.command, c.values, got, c.want)
			}
		}
	})
}

// everything is values setting every option of a command, so every flag is
// exercised.
func everything(command *panel.CatalogCommand) obj {
	values := obj{}
	for _, o := range command.Options {
		switch o.Kind {
		case panel.KindBoolean:
			values[o.ID] = true
		case panel.KindNumber:
			if o.Min != nil {
				values[o.ID] = *o.Min
			} else {
				values[o.ID] = 1.0
			}
		case panel.KindEnum:
			values[o.ID] = o.Choices[0]
		default:
			values[o.ID] = o.ID + "-value"
		}
	}
	if command.Argument != nil {
		values["goal"] = "-a goal -- with --flags in it"
	}
	return values
}

// attributeKey is the key the CLI stores an option under: --no-x is x,
// kebab-case is camelCase.
func attributeKey(flag string) string {
	name := strings.TrimPrefix(strings.TrimPrefix(flag, "--"), "no-")
	words := strings.Split(name, "-")
	for i := 1; i < len(words); i++ {
		if words[i] != "" {
			words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
		}
	}
	return strings.Join(words, "")
}

func asNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func TestBuildArgvAgainstTheRealProgram(t *testing.T) {
	for i := range panel.Catalog {
		command := &panel.Catalog[i]
		t.Run(command.ID+": accepted with every compatible option, and with none", func(t *testing.T) {
			all := everything(command)
			none := obj{}
			if command.Argument != nil && command.Argument.Required {
				none = obj{"goal": "g"}
			}
			// cases[0] is all itself, so the deletes below reach it too.
			cases := []obj{all, none}
			for _, option := range command.Options {
				if len(option.Conflicts) == 0 {
					continue
				}
				compatible := obj{}
				for k, v := range all {
					compatible[k] = v
				}
				for _, id := range option.Conflicts {
					delete(compatible, id)
				}
				cases = append(cases, compatible)
				delete(all, option.ID)
			}
			for _, values := range cases {
				argv, err := panel.BuildArgv(command.ID, values)
				if err != nil {
					t.Fatalf("BuildArgv(%q, %#v): %v", command.ID, values, err)
				}
				result := cli.ParseOnly(argv)
				if len(result.Calls) != 1 {
					t.Fatalf("%v: %d calls, exit %d, stderr %q", argv, len(result.Calls), result.Code, result.Stderr)
				}
				call := result.Calls[0]
				words := command.Words()
				if call.Name != words[len(words)-1] {
					t.Fatalf("%v ran %q", argv, call.Name)
				}
				if goal, ok := values["goal"].(string); ok {
					equal(t, call.Args, []string{goal})
				} else {
					equal(t, call.Args, []string{})
				}
				for _, o := range command.Options {
					given, ok := values[o.ID]
					if !ok {
						continue
					}
					key := attributeKey(o.Flag)
					got := call.Values[key]
					var want any
					switch {
					case strings.HasPrefix(o.Flag, "--no-"):
						want = false
					case o.Kind == panel.KindBoolean:
						want = true
					case command.ID == "auto" && o.Kind == panel.KindNumber:
						g, gok := asNumber(got)
						w, _ := asNumber(given)
						if !gok || g != w {
							t.Errorf("%s %s: got %#v, want %#v", command.ID, o.Flag, got, given)
						}
						continue
					default:
						want = jsString(given)
					}
					if got != want {
						t.Errorf("%s %s: got %#v, want %#v", command.ID, o.Flag, got, want)
					}
				}
			}
		})
	}
}

// The cases the TypeScript tests leave to the code alone: enum choices and NUL characters.
func TestBuildArgvChoicesAndNul(t *testing.T) {
	rejects(t, "auto", obj{"fixSeverity": "huge"}, "invalid_value", "auto --fix-severity must be one of: blocker, major, minor")
	rejects(t, "spec", obj{"goal": "a\x00b"}, "invalid_value", "spec goal must not contain a NUL character")
	rejects(t, "run", obj{"plan": "a\x00b"}, "invalid_value", "run --plan must not contain a NUL character")
}
