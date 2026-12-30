package capability

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// parsed is the agents block as a kalfa.yaml gives it, defaults included. The
// diff review is off: a product is reviewed all the same. policy.web is on.
func parsed(t *testing.T, agents map[string]any) config.Config {
	t.Helper()
	return parsedPolicy(t, agents, map[string]any{"review": false, "web": true})
}

func parsedPolicy(t *testing.T, agents, policy map[string]any) config.Config {
	t.Helper()
	cfg, issues := config.Parse(map[string]any{"agents": agents, "policy": policy})
	if len(issues) > 0 {
		t.Fatalf("config: %+v", issues)
	}
	return cfg
}

type m = map[string]any

func task(id, kind string) plan.Task { return plan.Task{ID: id, Kind: kind} }

func artist(capabilities ...any) m {
	return m{"provider": "command", "command": "gen {prompt_file} {output_dir}", "capabilities": append([]any{}, capabilities...)}
}

// blind is healthy with a codex CLI that has neither --image nor view_image.
func blind(ctx context.Context, binary string, args ...string) (string, error) {
	switch binary + " " + strings.Join(args, " ") {
	case "codex exec --help":
		return helpWithoutImage, nil
	case "codex features list":
		return "image_generation  stable  true\n", nil
	}
	return healthy(ctx, binary, args...)
}

func TestPick(t *testing.T) {
	claude, codex := m{"provider": "claude"}, m{"provider": "codex"}
	codexReadOnly := m{"provider": "codex", "sandbox": "read-only"}
	sightless := m{"provider": "claude", "disallowed_tools": []any{"Read"}}
	for _, tc := range []struct {
		name               string
		agents             m
		probe              Probe
		kind               string
		producer, reviewer string
		sees               bool
		// problems are texts of the error, in order; none means a Choice.
		problems []string
	}{
		{name: "document: the builder", kind: plan.KindDocument,
			agents: m{"builder": claude, "reviewer": codex}, producer: RoleBuilder, reviewer: RoleReviewer, sees: true},
		{name: "design: the builder", kind: plan.KindDesign,
			agents: m{"builder": claude, "reviewer": codex}, producer: RoleBuilder, reviewer: RoleReviewer, sees: true},
		{name: "research: the researcher", kind: plan.KindResearch,
			agents: m{"builder": claude, "reviewer": codex, "researcher": claude}, producer: RoleResearcher, reviewer: RoleReviewer, sees: true},
		{name: "research without a researcher", kind: plan.KindResearch,
			agents:   m{"builder": claude, "reviewer": codex},
			problems: []string{"T1 (research) needs web, and no researcher is configured: configure agents.researcher"}},
		{name: "research by a researcher without web", kind: plan.KindResearch,
			agents:   m{"builder": claude, "reviewer": claude, "researcher": codex},
			problems: []string{"T1 (research) needs web, which agents.researcher does not have (codex exec has no --search, and unexpected command)"}},

		{name: "asset: the artist before a builder that can", kind: plan.KindAsset,
			agents: m{"builder": codex, "reviewer": codex, "artist": artist("image_gen")}, producer: RoleArtist, reviewer: RoleReviewer, sees: true},
		{name: "asset: the builder when the artist cannot", kind: plan.KindAsset,
			agents: m{"builder": codex, "reviewer": claude, "artist": artist()}, producer: RoleBuilder, reviewer: RoleReviewer, sees: true},
		{name: "asset: the builder before the reviewer's vendor", kind: plan.KindAsset,
			agents: m{"builder": codex, "reviewer": m{"provider": "codex", "model": "other"}}, producer: RoleBuilder, reviewer: RoleReviewer, sees: true},
		{name: "asset: the reviewer's vendor last", kind: plan.KindAsset,
			agents: m{"builder": claude, "reviewer": codexReadOnly, "artist": artist()}, producer: RoleReviewerVendor, reviewer: RoleBuilder, sees: true},
		{name: "asset: the reviewer's capabilities narrow its vendor", kind: plan.KindAsset,
			agents:   m{"builder": claude, "reviewer": m{"provider": "codex", "capabilities": []any{"see"}}},
			problems: []string{"T1 (asset) needs image_gen, which no configured agent has; run kalfa doctor"}},
		{name: "asset: nobody", kind: plan.KindAsset,
			agents:   m{"builder": claude, "reviewer": claude},
			problems: []string{"T1 (asset) needs image_gen, which no configured agent has; run kalfa doctor"}},

		{name: "no reviewer", kind: plan.KindDocument, agents: m{"builder": claude},
			problems: []string{"T1 (document) is reviewed against criteria, and no reviewer is configured"}},
		{name: "neither a producer nor a reviewer", kind: plan.KindAsset, agents: m{"builder": claude},
			problems: []string{"needs image_gen", "no reviewer is configured"}},
		{name: "the builder reviews what the reviewer's own model made", kind: plan.KindResearch,
			agents:   m{"builder": codex, "reviewer": claude, "researcher": claude},
			producer: RoleResearcher, reviewer: RoleBuilder, sees: true},
		{name: "another model of one provider differs", kind: plan.KindDocument,
			agents: m{"builder": claude, "reviewer": m{"provider": "claude", "model": "opus"}}, producer: RoleBuilder, reviewer: RoleReviewer, sees: true},
		{name: "nothing differs: the configured reviewer", kind: plan.KindDocument,
			agents: m{"builder": claude, "reviewer": claude}, producer: RoleBuilder, reviewer: RoleReviewer, sees: true},
		{name: "a blind reviewer is passed over for an image", kind: plan.KindAsset, probe: blind,
			agents: m{"builder": claude, "reviewer": codex, "artist": artist("image_gen")}, producer: RoleArtist, reviewer: RoleBuilder, sees: true},
		{name: "a blind reviewer is passed over even when only the producer sees", kind: plan.KindDesign, probe: blind,
			agents: m{"builder": claude, "reviewer": codex}, producer: RoleBuilder, reviewer: RoleBuilder, sees: true},
		{name: "a blind reviewer still reviews a document", kind: plan.KindDocument, probe: blind,
			agents: m{"builder": claude, "reviewer": codex}, producer: RoleBuilder, reviewer: RoleReviewer},
		{name: "nobody sees", kind: plan.KindDesign, probe: blind,
			agents:   m{"builder": sightless, "reviewer": codex},
			problems: []string{"T1 (design) needs see to be reviewed: reviewer cannot see images"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := parsed(t, tc.agents)
			probe := tc.probe
			if probe == nil {
				probe = healthy
			}
			caps := Detect(context.Background(), cfg, probe)
			choice, err := Pick(cfg, caps, task("T1", tc.kind))
			if len(tc.problems) > 0 {
				all := CheckPlan(cfg, caps, plan.Plan{Tasks: []plan.Task{task("T1", tc.kind)}})
				if err == nil || len(all) != len(tc.problems) {
					t.Fatalf("Pick: %v; CheckPlan: %v; want %q", err, all, tc.problems)
				}
				for i, want := range tc.problems {
					if got := all[i].Error(); !strings.Contains(got, want) || !strings.Contains(got, "run kalfa doctor") {
						t.Errorf("problem %d = %q, want %q", i, got, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if choice.Role != tc.producer || choice.ReviewerRole != tc.reviewer || choice.ReviewerSees != tc.sees {
				t.Errorf("made by %s, reviewed by %s (sees %v); want %s, %s (%v)", choice.Role, choice.ReviewerRole,
					choice.ReviewerSees, tc.producer, tc.reviewer, tc.sees)
			}
		})
	}
}

func TestResearchIsRefusedWhileWebIsOff(t *testing.T) {
	claude := m{"provider": "claude"}
	research := plan.Plan{Tasks: []plan.Task{task("T1", plan.KindResearch)}}
	for name, agents := range map[string]m{
		"with a researcher":    {"builder": claude, "reviewer": claude, "researcher": claude},
		"without a researcher": {"builder": claude, "reviewer": claude},
	} {
		for policyName, policy := range map[string]m{
			"unset": {"review": false},
			"false": {"review": false, "web": false},
		} {
			t.Run(name+", "+policyName, func(t *testing.T) {
				_, err := Require(context.Background(), parsedPolicy(t, agents, policy), healthy, research)
				var refused *PlanError
				if !errors.As(err, &refused) || len(refused.Problems) != 1 {
					t.Fatalf("err = %v, want one problem", err)
				}
				want := "T1 (research) needs web, and policy.web is off: set policy.web: true in kalfa.yaml" + doctorHint
				if got := refused.Problems[0].Error(); got != want {
					t.Errorf("problem = %q, want %q", got, want)
				}
			})
		}
	}
	// Nothing else needs policy.web.
	cfg := parsedPolicy(t, m{"builder": claude, "reviewer": claude}, m{"review": false})
	if _, err := Pick(cfg, Detect(context.Background(), cfg, healthy), task("T1", plan.KindDocument)); err != nil {
		t.Error(err)
	}
}

func TestTheReviewersVendorMakesTheAssetAndTheBuilderReviewsItReadOnly(t *testing.T) {
	cfg := parsed(t, m{
		"builder":  m{"provider": "claude", "model": "sonnet", "disallowed_tools": []any{"Read(.env)"}},
		"reviewer": m{"provider": "codex", "sandbox": "read-only"},
	})
	choice, err := Pick(cfg, Detect(context.Background(), cfg, healthy), task("T1", plan.KindAsset))
	if err != nil {
		t.Fatal(err)
	}
	if choice.Role != RoleReviewerVendor || choice.Producer.Provider != "codex" || choice.Producer.Sandbox != "workspace-write" {
		t.Errorf("producer = %s %+v", choice.Role, choice.Producer)
	}
	r := choice.Reviewer
	if choice.ReviewerRole != RoleBuilder || r.Provider != "claude" || *r.Model != "sonnet" || !choice.ReviewerSees || choice.ReviewerImageFlag {
		t.Errorf("reviewer = %+v", choice)
	}
	if r.PermissionMode != "dontAsk" || !reflect.DeepEqual(r.Tools, config.ClaudeReviewerTools) ||
		!reflect.DeepEqual(r.AllowedTools, config.ClaudeReviewerAllowedTools) {
		t.Errorf("the reviewer is not read-only: %+v", r)
	}
	for _, tool := range append([]string{"Read(.env)"}, config.ClaudeReviewerDisallowedTools...) {
		if !slices.Contains(r.DisallowedTools, tool) {
			t.Errorf("disallowed_tools = %q, want %s among them", r.DisallowedTools, tool)
		}
	}
	if cfg.Agents.Reviewer.Sandbox != "read-only" || cfg.Agents.Builder.PermissionMode != "bypassPermissions" {
		t.Errorf("the config was modified: %+v", cfg.Agents)
	}
}

func TestReadOnlyBuilder(t *testing.T) {
	codex, ok := readOnly(codexAgent("workspace-write"))
	if !ok || codex.Sandbox != "read-only" {
		t.Errorf("codex = %+v, %v", codex, ok)
	}
	narrow, ok := readOnly(config.Agent{Provider: "claude", Tools: []string{"Read", "Edit"}})
	if !ok || !reflect.DeepEqual(narrow.Tools, []string{"Read"}) {
		t.Errorf("tools = %q, %v; want no tool the builder lacks", narrow.Tools, ok)
	}
	for _, agent := range []config.Agent{
		{Provider: config.ProviderCommand},
		{Provider: "claude", Tools: []string{"Bash"}},
	} {
		if _, ok := readOnly(agent); ok {
			t.Errorf("%+v can review", agent)
		}
	}
}

func TestACommandAgentNeverReviews(t *testing.T) {
	// The schema refuses this config; routing does not rely on that.
	cfg := parsed(t, m{"builder": m{"provider": "claude"}, "reviewer": m{"provider": "claude"}})
	cfg.Agents.Reviewer = &config.Agent{Provider: config.ProviderCommand, Capabilities: []string{See}}
	choice, err := Pick(cfg, Detect(context.Background(), cfg, healthy), task("T1", plan.KindDesign))
	if err != nil || choice.ReviewerRole != RoleBuilder {
		t.Errorf("choice = %+v, %v", choice, err)
	}
}

func TestRequire(t *testing.T) {
	count := 0
	probe := func(ctx context.Context, binary string, args ...string) (string, error) {
		count++
		return healthy(ctx, binary, args...)
	}
	cfg := parsed(t, m{"builder": m{"provider": "claude"}, "reviewer": m{"provider": "claude"}})

	caps, err := Require(context.Background(), cfg, probe, plan.Plan{Tasks: []plan.Task{task("T1", ""), task("T2", plan.KindBuild)}})
	if caps != nil || err != nil || count != 0 {
		t.Errorf("only build tasks: %v, %v, %d probes", caps, err, count)
	}

	_, err = Require(context.Background(), cfg, probe, plan.Plan{Tasks: []plan.Task{
		task("T3", plan.KindAsset), task("T1", ""), task("T2", plan.KindResearch), task("T4", plan.KindDocument)}})
	var problems *PlanError
	if !errors.As(err, &problems) || len(problems.Problems) != 2 || count == 0 {
		t.Fatalf("err = %v after %d probes", err, count)
	}
	if text := err.Error(); strings.Index(text, "T3 (asset)") < 0 || strings.Index(text, "T3 (asset)") > strings.Index(text, "T2 (research)") {
		t.Errorf("not in plan order:\n%s", text)
	}

	codex := parsed(t, m{"builder": m{"provider": "claude"}, "reviewer": m{"provider": "claude"}, "researcher": m{"provider": "codex"}})
	_, err = Require(context.Background(), codex, func(ctx context.Context, binary string, args ...string) (string, error) {
		if binary == "codex" && slices.Contains(args, "--help") {
			return helpWithImage, nil
		}
		return healthy(ctx, binary, args...)
	}, plan.Plan{Tasks: []plan.Task{task("T2", plan.KindResearch)}})
	if !errors.As(err, &problems) || !strings.Contains(err.Error(), "(codex has no --search flag)") {
		t.Errorf("a codex researcher without the flag: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Require(ctx, cfg, probe, plan.Plan{Tasks: []plan.Task{task("T1", plan.KindAsset)}}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
