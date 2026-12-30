package runner

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The reviewer of a build task opens the images its gates left (docs/VISUAL.md
// V2).

const shotArtifact = ".kalfa/runs/testrun/artifacts/T1/1/gates/screens/outputs/shots/review.png"

func screensGate() map[string]any {
	return outputsGate("screens", []any{"shots/*"}, "emit", "shots/review.png", "shots/log.txt")
}

func reviewNotes(h productHarness) []string {
	notes := []string{}
	for _, e := range h.journal.Read() {
		if e["type"] == "agent_note" {
			notes = append(notes, e["note"].(string))
		}
	}
	return notes
}

func TestBuildReviewSeesGateScreenshots(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	// Both reviews block on the screenshot, by the path they were given.
	reviewer := &productAgent{label: "r", step: func(_ int, _ string, opts agents.InvokeOptions) types.AgentRun {
		if len(opts.Images) != 1 || !filepath.IsAbs(opts.Images[0]) || !exists(opts.Images[0]) {
			t.Errorf("images = %v", opts.Images)
			return types.AgentRun{}
		}
		return reviewJSON(t, 0.002, finding("blocker", "the panes overlap", "file", filepath.ToSlash(opts.Images[0]), "claim", "file_changed"))
	}}
	h := newProductHarness(t, repo, productSetup{
		tasks: []any{task("T1", "code")}, gates: []any{screensGate()},
		policy: []any{"max_attempts", 1, "review_second_opinion", true},
		stubs:  map[string]*productAgent{"builder": {label: "b", step: puts(t, "a.txt", "x\n")}, "reviewer": reviewer},
	})
	h.run(t)
	h.expect(t, "T1", state.TaskBlocked, 1)

	if reviewer.calls() != 2 {
		t.Fatalf("reviews = %d, want a second opinion", reviewer.calls())
	}
	shot := filepath.Join(repo, filepath.FromSlash(shotArtifact))
	for i, opts := range reviewer.opts {
		if !reflect.DeepEqual(opts.Images, []string{shot}) || !opts.ImageFlag {
			t.Errorf("review %d: images %v, flag %v", i+1, opts.Images, opts.ImageFlag)
		}
		expectContains(t, "the review prompt", reviewer.prompts[i],
			"- `"+filepath.ToSlash(shot)+"` (image; screenshot of page \"review\", from gate \"screens\")\n")
		// The gate's own command, further up, names the file as well.
		if _, section, _ := strings.Cut(reviewer.prompts[i], "## The screenshots"); strings.Contains(section, "log.txt") {
			t.Error("the reviewer was given an output that is no image")
		}
	}
	reviewed := false
	for _, e := range h.journal.Read() {
		if e["type"] == "review_done" {
			reviewed = true
			f := e["findings"].([]any)[0].(map[string]any)
			if f["file"] != shotArtifact || e["blocking"] != float64(1) {
				t.Errorf("review_done = %v", e)
			}
		}
	}
	if !reviewed {
		t.Error("no review_done")
	}
	if notes := reviewNotes(h); len(notes) != 0 {
		t.Errorf("notes = %q", notes)
	}
}

// Each attempt has its own copy of a screenshot, and the same complaint about
// it is still the same complaint: it does not land as review churn.
func TestBuildReviewRepeatedScreenshotFindingIsNoChurn(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	reviewer := &productAgent{label: "r", step: func(_ int, _ string, opts agents.InvokeOptions) types.AgentRun {
		return reviewJSON(t, 0.002, finding("blocker", "the panes overlap", "file", filepath.ToSlash(opts.Images[0]), "claim", "file_changed"))
	}}
	h := newProductHarness(t, repo, productSetup{
		tasks: []any{task("T1", "code")}, gates: []any{screensGate()},
		policy: []any{"max_attempts", 2, "review_second_opinion", false, "on_review_churn", "land"},
		stubs:  map[string]*productAgent{"builder": {label: "b", step: puts(t, "a.txt", "x\n")}, "reviewer": reviewer},
	})
	h.run(t)
	h.expect(t, "T1", state.TaskBlocked, 2)
	if a, b := reviewer.opts[0].Images[0], reviewer.opts[1].Images[0]; a == b {
		t.Errorf("both attempts were shown %s", a)
	}
}

func TestBuildReviewByAReviewerThatCannotSee(t *testing.T) {
	t.Parallel()
	const blindNote = "the reviewer could not see the screenshots: left out of capabilities, which narrows what was detected"
	for name, own := range map[string]string{"alone": "", "after the reviewer's own note": "answered late"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRunnerRepo(t)
			reviewer := &productAgent{label: "r", step: func(int, string, agents.InvokeOptions) types.AgentRun {
				run := cleanReview()
				if own != "" {
					run.Note = &own
				}
				return run
			}}
			h := newProductHarness(t, repo, productSetup{
				tasks: []any{task("T1", "code")}, gates: []any{screensGate()},
				agents: map[string]any{
					"builder":  map[string]any{"provider": "claude"},
					"reviewer": map[string]any{"provider": "codex", "capabilities": []any{}},
				},
				stubs: map[string]*productAgent{"builder": {label: "b", step: puts(t, "a.txt", "x\n")}, "reviewer": reviewer},
			})
			h.run(t)
			h.expect(t, "T1", state.TaskDone, 1)
			if opts := reviewer.opts[0]; opts.Images != nil || opts.ImageFlag {
				t.Errorf("images %v, flag %v", opts.Images, opts.ImageFlag)
			}
			expectContains(t, "the review prompt", reviewer.prompts[0], "you could not see")
			want := blindNote
			if own != "" {
				want = own + "; " + blindNote
			}
			if notes := reviewNotes(h); !reflect.DeepEqual(notes, []string{want}) {
				t.Errorf("notes = %q, want %q", notes, want)
			}
		})
	}
}

func TestBuildReviewWithoutImagesProbesNothing(t *testing.T) {
	t.Parallel()
	repo := newRunnerRepo(t)
	reviewer := &productAgent{label: "r", step: func(int, string, agents.InvokeOptions) types.AgentRun { return cleanReview() }}
	h := newProductHarness(t, repo, productSetup{
		tasks: []any{task("T1", "code")},
		gates: []any{outputsGate("logs", []any{"shots/*"}, "emit", "shots/log.txt")},
		stubs: map[string]*productAgent{"builder": {label: "b", step: puts(t, "a.txt", "x\n")}, "reviewer": reviewer},
	})
	h.run(t)
	h.expect(t, "T1", state.TaskDone, 1)
	if len(h.probe.calls) != 0 {
		t.Errorf("probed %v", h.probe.calls)
	}
	if reviewer.calls() != 1 || strings.Contains(reviewer.prompts[0], "## The screenshots") || reviewer.opts[0].Images != nil {
		t.Error("the review is not the plain one")
	}
}
