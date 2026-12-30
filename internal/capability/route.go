package capability

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The roles a Choice names. All but RoleReviewerVendor are the agent's key
// under `agents` in the config.
const (
	RoleBuilder    = "builder"
	RoleReviewer   = "reviewer"
	RoleResearcher = "researcher"
	RoleArtist     = "artist"
	// RoleReviewerVendor is a copy of the reviewer's agent that can write.
	RoleReviewerVendor = "reviewer-vendor"
)

// Choice is who makes a non-build task's product and who reviews it.
type Choice struct {
	// Role is the producer's role, one of the Role constants.
	Role string
	// Producer is the agent as configured, except that a claude researcher
	// also has the WebFetch rules of policy.web_allow and policy.web_deny.
	Producer config.Agent
	// ProducerSearch is where a codex producer's CLI takes the flag for web
	// search. Set only for a research task: no other producer is to search.
	ProducerSearch types.CodexSearch
	// ReviewerRole is RoleReviewer, or RoleBuilder for the builder in a
	// read-only form; Reviewer is then that form, not the configured builder.
	ReviewerRole string
	Reviewer     config.Agent
	// ReviewerSees is whether the reviewer can look at an image file, and
	// ReviewerImageFlag whether its CLI takes images through --image.
	ReviewerSees      bool
	ReviewerImageFlag bool
}

// doctorHint ends every error about a task no configured agent can do.
const doctorHint = "; run kalfa doctor to see what each agent can do"

// Pick decides who makes the task's product and who reviews it (B2, ADR
// 0345). caps is what Detect found for cfg. The task must not be a build
// task: those are the runner's. The error has every problem of the task.
func Pick(cfg config.Config, caps []AgentCaps, task plan.Task) (Choice, error) {
	choice, problems := pick(cfg, caps, task)
	if len(problems) > 0 {
		return Choice{}, errors.Join(problems...)
	}
	return choice, nil
}

// CheckPlan is every problem of every non-build task, in plan order.
func CheckPlan(cfg config.Config, caps []AgentCaps, p plan.Plan) []error {
	var out []error
	for _, task := range p.Tasks {
		if task.IsProduct() {
			_, problems := pick(cfg, caps, task)
			out = append(out, problems...)
		}
	}
	return out
}

// PlanError is a plan with tasks the configured agents cannot carry out.
type PlanError struct{ Problems []error }

func (e *PlanError) Error() string {
	var b strings.Builder
	b.WriteString("the configured agents cannot carry out this plan:")
	for _, problem := range e.Problems {
		b.WriteString("\n  " + problem.Error())
	}
	return b.String()
}

// Require is the check `kalfa validate` and everything that starts a run
// share: it detects what the agents can do and returns that, or a *PlanError.
// A plan with only build tasks needs nothing, so no process is started and
// both results are nil. A nil probe is ProbeCLI. When ctx ends during the
// detection the error wraps ctx's, because what was detected then means
// nothing.
func Require(ctx context.Context, cfg config.Config, probe Probe, p plan.Plan) ([]AgentCaps, error) {
	if !slices.ContainsFunc(p.Tasks, plan.Task.IsProduct) {
		return nil, nil
	}
	caps := Detect(ctx, cfg, probe)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("stopped while checking what the agents can do: %w", err)
	}
	if problems := CheckPlan(cfg, caps, p); len(problems) > 0 {
		return nil, &PlanError{Problems: problems}
	}
	return caps, nil
}

func pick(cfg config.Config, caps []AgentCaps, task plan.Task) (Choice, []error) {
	name := task.ID + " (" + task.KindOrBuild() + ")"
	if !task.IsProduct() {
		return Choice{}, []error{errors.New(name + " is a build task, which is not routed by capability")}
	}
	var choice Choice
	var problems []error
	role, producer, problem := pickProducer(cfg, caps, task.KindOrBuild())
	if problem != "" {
		problems = append(problems, errors.New(name+" "+problem+doctorHint))
	}
	choice.Role, choice.Producer = role, producer
	if role == RoleResearcher {
		choice.ProducerSearch = of(caps, role).SearchFlag
	}
	reviewer, problem := pickReviewer(cfg, caps, task.KindOrBuild(), producer)
	if problem != "" {
		problems = append(problems, errors.New(name+" "+problem+doctorHint))
	}
	choice.ReviewerRole, choice.Reviewer = reviewer.role, reviewer.agent
	choice.ReviewerSees, choice.ReviewerImageFlag = reviewer.sees, reviewer.imageFlag
	return choice, problems
}

// of is what Detect found for the role; nothing when it is not configured.
func of(caps []AgentCaps, role string) AgentCaps {
	for _, c := range caps {
		if c.Role == role {
			return c
		}
	}
	return AgentCaps{Role: role}
}

// pickProducer is the agent that makes a product of the kind, or the problem
// that leaves the task without one.
func pickProducer(cfg config.Config, caps []AgentCaps, kind string) (role string, agent config.Agent, problem string) {
	switch kind {
	case plan.KindResearch:
		if !cfg.Policy.WebOn() {
			return "", config.Agent{}, "needs web, and policy.web is off: set policy.web: true in kalfa.yaml"
		}
		if cfg.Agents.Researcher == nil {
			return "", config.Agent{}, "needs web, and no researcher is configured: configure agents.researcher"
		}
		if researcher := of(caps, RoleResearcher); !researcher.Has(Web) {
			why := ""
			for _, r := range researcher.Results {
				if r.Capability == Web && r.Detail != "" {
					why = " (" + r.Detail + ")"
				}
			}
			return "", config.Agent{}, "needs web, which agents.researcher does not have" + why
		}
		return RoleResearcher, withHostRules(*cfg.Agents.Researcher, cfg.Policy), ""
	case plan.KindAsset:
		if cfg.Agents.Artist != nil && of(caps, RoleArtist).Has(ImageGen) {
			return RoleArtist, *cfg.Agents.Artist, ""
		}
		if of(caps, RoleBuilder).Has(ImageGen) {
			return RoleBuilder, cfg.Agents.Builder, ""
		}
		if vendor, ok := reviewerVendor(cfg.Agents.Reviewer, of(caps, RoleReviewer)); ok {
			return RoleReviewerVendor, vendor, ""
		}
		return "", config.Agent{}, "needs image_gen, which no configured agent has"
	}
	return RoleBuilder, cfg.Agents.Builder, ""
}

// reviewerVendor is a copy of the reviewer's agent that can write images. The
// reviewer itself is usually read-only, so what counts is its CLI, narrowed
// by its `capabilities`.
func reviewerVendor(reviewer *config.Agent, caps AgentCaps) (config.Agent, bool) {
	if reviewer == nil || reviewer.Provider != "codex" || !caps.CLIImageGen {
		return config.Agent{}, false
	}
	if reviewer.Capabilities != nil && !slices.Contains(reviewer.Capabilities, ImageGen) {
		return config.Agent{}, false
	}
	vendor := *reviewer
	vendor.Sandbox = "workspace-write"
	return vendor, true
}

// candidate is an agent that may review a product.
type candidate struct {
	role            string
	agent           config.Agent
	sees, imageFlag bool
}

// pickReviewer is the agent that judges a product of the kind that producer
// made, or the problem that leaves the task without one. producer is the zero
// Agent when the task has none.
func pickReviewer(cfg config.Config, caps []AgentCaps, kind string, producer config.Agent) (candidate, string) {
	if cfg.Agents.Reviewer == nil {
		return candidate{}, "is reviewed against criteria, and no reviewer is configured: configure agents.reviewer"
	}
	var candidates []candidate
	add := func(role string, agent config.Agent) {
		found := of(caps, role)
		candidates = append(candidates, candidate{role, agent, found.Has(See), found.ImageFlag})
	}
	// A command agent makes files; it cannot judge them.
	if cfg.Agents.Reviewer.Provider != config.ProviderCommand {
		add(RoleReviewer, *cfg.Agents.Reviewer)
	}
	if agent, ok := readOnly(cfg.Agents.Builder); ok {
		add(RoleBuilder, agent)
	}
	if len(candidates) == 0 {
		return candidate{}, "is reviewed against criteria, and no configured agent can review: configure agents.reviewer"
	}
	if kind == plan.KindAsset || kind == plan.KindDesign {
		candidates = slices.DeleteFunc(candidates, func(c candidate) bool { return !c.sees })
		if len(candidates) == 0 {
			return candidate{}, "needs see to be reviewed: reviewer cannot see images, and neither can the builder"
		}
	}
	for _, c := range candidates {
		if !SameModel(c.agent, producer) {
			return c, ""
		}
	}
	return candidates[0], ""
}

// SameModel is whether two agents are the same model of the same provider. No
// model is the CLI's default, which is not taken to be any named one.
func SameModel(a, b config.Agent) bool {
	model := func(agent config.Agent) string {
		if agent.Model == nil {
			return ""
		}
		return *agent.Model
	}
	return a.Provider == b.Provider && model(a) == model(b)
}

// readOnly is the builder as a reviewer: the permissions and tools a reviewer
// of its provider gets by default, and nothing the builder's own config takes
// away. It is false when the builder cannot review: a command, or a claude
// agent that cannot read files.
func readOnly(builder config.Agent) (config.Agent, bool) {
	out := builder
	out.Sandbox = "read-only"
	if builder.Provider != "claude" {
		return out, builder.Provider != config.ProviderCommand
	}
	if !hasTool(builder.Tools, "Read") || deniesTool(builder.DisallowedTools, "Read") {
		return config.Agent{}, false
	}
	// From the provider alone: ApplyReviewerDefaults keeps every key that is
	// set, and a parsed builder has its write permissions set.
	defaults, issues := config.ParseAgent(config.ApplyReviewerDefaults(map[string]any{"provider": "claude"}))
	if len(issues) > 0 {
		return config.Agent{}, false
	}
	out.PermissionMode = defaults.PermissionMode
	out.StrictMCPConfig = defaults.StrictMCPConfig
	out.AllowedTools = defaults.AllowedTools
	out.Tools = slices.DeleteFunc(slices.Clone(defaults.Tools), func(tool string) bool {
		return !hasTool(builder.Tools, tool)
	})
	out.DisallowedTools = slices.Concat(defaults.DisallowedTools, builder.DisallowedTools)
	return out, true
}
