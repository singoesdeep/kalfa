// Package capability finds out what each configured agent can do: look at an
// image, read the web, make an image (docs/BEYOND-TESTS.md B2). Nothing is
// assumed: a capability that cannot be established is not available.
package capability

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The capabilities, by their names in the config.
const (
	// See is opening an image file and describing it.
	See = "see"
	// Web is searching for and fetching pages.
	Web = "web"
	// ImageGen is writing a raster image file.
	ImageGen = "image_gen"
)

// How says how a Result was established.
type How string

// The values of How.
const (
	Probed       How = "probed"
	Declared     How = "declared"
	NotAvailable How = "not available"
)

// Result is one capability of one agent.
type Result struct {
	Capability string
	Available  bool
	How        How
	// Detail is why, on one line.
	Detail string
}

// AgentCaps is what one configured agent can do.
type AgentCaps struct {
	// Role is the agent's key under `agents` in the config.
	Role  string
	Agent config.Agent
	// Results has every capability once: see, web, image_gen.
	Results []Result
	// ImageFlag is whether `codex exec` takes --image. It is a fact about the
	// CLI, whatever the config narrows; false for other providers.
	ImageFlag bool
	// SearchFlag is where the codex CLI takes --search. Like ImageFlag it is a
	// fact about the CLI, whatever the config narrows.
	SearchFlag types.CodexSearch
	// CLIImageGen is whether the codex CLI has image generation enabled, even
	// when this agent's sandbox or its config keeps it from using it.
	CLIImageGen bool
}

// Has is whether the agent has the capability.
func (a AgentCaps) Has(capability string) bool {
	for _, r := range a.Results {
		if r.Capability == capability {
			return r.Available
		}
	}
	return false
}

// matched holds every string that is looked for in what the CLIs print. The
// codex ones were read off codex-cli 0.172.0; testdata has its output.
var matched = struct {
	imageFlag, searchFlag, viewImage, imageGeneration string
	// version is a version number, which every `--version` answer has.
	version *regexp.Regexp
}{
	imageFlag:       "--image",
	searchFlag:      "--search",
	viewImage:       "view_image",
	imageGeneration: "image_generation",
	version:         regexp.MustCompile(`\d+\.\d+`),
}

// Detect finds out what the builder, the reviewer, the researcher and the
// artist can do, in that order, leaving out those not configured. Each
// distinct CLI command runs at most once per call. A nil probe is ProbeCLI.
func Detect(ctx context.Context, cfg config.Config, probe Probe) []AgentCaps {
	if probe == nil {
		probe = ProbeCLI
	}
	d := &detector{ctx: ctx, probe: probe, answers: map[string]answer{}}
	builder := cfg.Agents.Builder
	var out []AgentCaps
	for _, role := range []struct {
		name  string
		agent *config.Agent
	}{
		{"builder", &builder},
		{"reviewer", cfg.Agents.Reviewer},
		{"researcher", cfg.Agents.Researcher},
		{"artist", cfg.Agents.Artist},
	} {
		if role.agent != nil {
			out = append(out, d.agent(role.name, *role.agent))
		}
	}
	return out
}

type answer struct {
	output string
	err    error
}

// detector is one Detect call: the probe and what it has answered so far.
type detector struct {
	ctx     context.Context
	probe   Probe
	answers map[string]answer
}

func (d *detector) run(binary string, args ...string) (string, error) {
	key := strings.Join(append([]string{binary}, args...), " ")
	a, ok := d.answers[key]
	if !ok {
		a.output, a.err = d.probe(d.ctx, binary, args...)
		d.answers[key] = a
	}
	return a.output, a.err
}

// works is an error unless the CLI reports a version.
func (d *detector) works(binary string) error {
	out, err := d.run(binary, "--version")
	if err != nil {
		return err
	}
	if !matched.version.MatchString(out) {
		return fmt.Errorf("`%s --version` printed no version", binary)
	}
	return nil
}

func (d *detector) agent(role string, agent config.Agent) AgentCaps {
	caps := AgentCaps{Role: role, Agent: agent}
	switch agent.Provider {
	case config.ProviderCommand:
		// The declaration is all there is: nothing to narrow, nothing to run.
		caps.Results = declared(agent.Capabilities)
		return caps
	case "claude":
		if err := d.works("claude"); err != nil {
			caps.Results = nothing(err.Error())
		} else {
			caps.Results = claude(agent)
		}
	case "codex":
		if err := d.works("codex"); err != nil {
			caps.Results = nothing(err.Error())
		} else {
			d.codex(&caps)
		}
	default:
		caps.Results = nothing("unknown provider " + agent.Provider)
	}
	narrow(caps.Results, agent.Capabilities)
	return caps
}

func yes(capability, detail string) Result {
	return Result{Capability: capability, Available: true, How: Probed, Detail: detail}
}

func no(capability, detail string) Result {
	return Result{Capability: capability, How: NotAvailable, Detail: detail}
}

// nothing is every capability not available, for one reason.
func nothing(detail string) []Result {
	return []Result{no(See, detail), no(Web, detail), no(ImageGen, detail)}
}

func declared(capabilities []string) []Result {
	results := nothing("the config does not declare it")
	for i, r := range results {
		if slices.Contains(capabilities, r.Capability) {
			results[i] = Result{
				Capability: r.Capability, Available: true, How: Declared, Detail: "declared in the config",
			}
		}
	}
	return results
}

// narrow applies the agent's `capabilities` to what was detected: it takes
// away, and never adds. Nil leaves everything as detected.
func narrow(results []Result, capabilities []string) {
	if capabilities == nil {
		return
	}
	for i, r := range results {
		listed := slices.Contains(capabilities, r.Capability)
		switch {
		case listed && !r.Available:
			results[i].Detail += " (capabilities asks for it)"
		case !listed && r.Available:
			results[i] = no(r.Capability, "left out of capabilities, which narrows what was detected")
		}
	}
}

// claude is what a working claude CLI can do with the agent's tools.
func claude(agent config.Agent) []Result {
	needs := func(capability string, tools ...string) Result {
		for _, tool := range tools {
			if !hasTool(agent.Tools, tool) {
				return no(capability, "the agent's tools do not include "+tool)
			}
			if deniesTool(agent.DisallowedTools, tool) {
				return no(capability, "the agent's disallowed_tools include "+tool)
			}
		}
		return yes(capability, "has "+strings.Join(tools, " and "))
	}
	return []Result{
		needs(See, "Read"),
		needs(Web, "WebSearch", "WebFetch"),
		no(ImageGen, "claude cannot make images"),
	}
}

// hasTool is whether a `tools` list, as `claude --tools` reads it, has the
// tool. No list, and the word "default", mean every tool.
func hasTool(tools []string, tool string) bool {
	if len(tools) == 0 {
		return true
	}
	for _, entry := range tools {
		for _, name := range splitRules(entry) {
			if name == tool || name == "default" {
				return true
			}
		}
	}
	return false
}

// deniesTool is whether a `disallowed_tools` list takes the whole tool away.
// A rule for some of its uses, like WebFetch(domain:example.com), does not.
func deniesTool(rules []string, tool string) bool {
	for _, entry := range rules {
		for _, rule := range splitRules(entry) {
			name, whole := wholeTool(rule)
			if !whole {
				continue
			}
			// The name may be a pattern, as in `*`. A malformed one denies
			// nothing.
			if ok, err := path.Match(name, tool); err == nil && ok {
				return true
			}
		}
	}
	return false
}

// splitRules splits one entry of a tool list at the commas and spaces that
// are not inside parentheses, as the claude CLI does.
func splitRules(entry string) []string {
	depth := 0
	return strings.FieldsFunc(entry, func(r rune) bool {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}
		return depth <= 0 && (r == ',' || r == ' ')
	})
}

// codex fills in what a working codex CLI can do in the agent's sandbox.
func (d *detector) codex(caps *AgentCaps) {
	help, helpErr := d.run("codex", "exec", "--help")
	caps.ImageFlag = helpErr == nil && listsFlag(help, matched.imageFlag)

	features, featuresErr := d.features()
	caps.CLIImageGen = features[matched.imageGeneration]

	var see Result
	switch {
	case caps.ImageFlag:
		see = yes(See, "codex exec takes "+matched.imageFlag)
	case features[matched.viewImage]:
		see = yes(See, "codex has "+matched.viewImage+" enabled")
	case helpErr != nil:
		see = no(See, helpErr.Error())
	case featuresErr != nil:
		see = no(See, "codex exec has no "+matched.imageFlag+", and "+featuresErr.Error())
	default:
		see = no(See, "codex exec has no "+matched.imageFlag+" and "+matched.viewImage+" is not enabled")
	}

	var imageGen Result
	switch {
	case featuresErr != nil:
		imageGen = no(ImageGen, featuresErr.Error())
	case !caps.CLIImageGen:
		imageGen = no(ImageGen, "codex does not have "+matched.imageGeneration+" enabled")
	case !writes(caps.Agent.Sandbox):
		imageGen = no(ImageGen, "codex has "+matched.imageGeneration+" enabled, but the agent's sandbox, "+
			caps.Agent.Sandbox+", cannot write files")
	default:
		imageGen = yes(ImageGen, "codex has "+matched.imageGeneration+" enabled")
	}

	var web Result
	caps.SearchFlag, web = d.codexSearch(help, helpErr)
	caps.Results = []Result{see, web, imageGen}
}

// codexSearch finds the flag for web search, given what `codex exec --help`
// answered. The help of codex itself is asked for only when that lacks it.
func (d *detector) codexSearch(execHelp string, execErr error) (types.CodexSearch, Result) {
	flag := matched.searchFlag
	if execErr == nil && listsFlag(execHelp, flag) {
		return types.CodexSearchExec, yes(Web, "codex exec takes "+flag)
	}
	help, err := d.run("codex", "--help")
	switch {
	case err == nil && listsFlag(help, flag):
		return types.CodexSearchTopLevel, yes(Web, "codex takes "+flag+" before exec")
	case execErr != nil:
		return types.CodexSearchNone, no(Web, execErr.Error())
	case err != nil:
		return types.CodexSearchNone, no(Web, "codex exec has no "+flag+", and "+err.Error())
	}
	return types.CodexSearchNone, no(Web, "codex has no "+flag+" flag")
}

// writes is whether an agent in the sandbox can write files.
func writes(sandbox string) bool {
	return sandbox == "workspace-write" || sandbox == "danger-full-access"
}

// features is the features `codex features list` shows as enabled.
func (d *detector) features() (map[string]bool, error) {
	out, err := d.run("codex", "features", "list")
	if err != nil {
		return nil, err
	}
	enabled, ok := enabledFeatures(out)
	if !ok {
		return nil, fmt.Errorf("`codex features list` printed no feature")
	}
	return enabled, nil
}

// enabledFeatures reads one feature per line: its name first, its stage in
// words, and true or false last. ok is false when no line reads like that.
func enabledFeatures(output string) (enabled map[string]bool, ok bool) {
	enabled = map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[len(fields)-1] {
		case "true":
			enabled[fields[0]] = true
			ok = true
		case "false":
			ok = true
		}
	}
	return enabled, ok
}

// listsFlag is whether a help text defines the flag: a line that starts with
// flags, one of which is exactly this one. Prose that mentions it is not.
func listsFlag(help, flag string) bool {
	for _, line := range strings.Split(help, "\n") {
		for _, word := range strings.Fields(line) {
			if !strings.HasPrefix(word, "-") {
				break
			}
			word, _, _ = strings.Cut(strings.TrimSuffix(word, ","), "=")
			if word == flag {
				return true
			}
		}
	}
	return false
}
