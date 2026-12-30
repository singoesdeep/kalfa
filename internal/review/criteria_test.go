package review

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
)

const (
	hammer = "reads as a hammer"
	noText = "has no text"
)

func criteriaOptions(t *testing.T, reviewer agents.Invoker, rec *recorder) CriteriaOptions {
	return CriteriaOptions{
		Reviewer: reviewer,
		Task:     plan.Task{ID: "T4", Title: "Icon", Kind: plan.KindAsset, Criteria: []string{hammer, noText}},
		Cwd:      t.TempDir(),
		Files:    []string{"assets/icon.png", "assets/notes.md"},
		CanSee:   true,
		Policy:   config.Policy{BlockingSeverity: "major"},
		Capture:  rec.capture,
	}
}

func verdictJSON(number, verdict, saw string, files ...string) string {
	if files == nil {
		files = []string{}
	}
	named, _ := json.Marshal(files)
	return `{"criterion":` + number + `,"verdict":"` + verdict + `","saw":"` + saw + `","files":` + string(named) + `}`
}

func answerJSON(verdicts []string, findings ...string) string {
	return `{"criteria":[` + strings.Join(verdicts, ",") + `],"findings":[` + strings.Join(findings, ",") + `]}`
}

var (
	met1 = verdictJSON("1", "met", "a hammer", "assets/icon.png")
	met2 = verdictJSON("2", "met", "no letters", "assets/icon.png")
)

func reviewCriteria(t *testing.T, text string) CriteriaResult {
	t.Helper()
	r, err := ReviewCriteria(context.Background(), criteriaOptions(t, &stubReviewer{label: "codex", run: okRun(text)}, &recorder{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Verdicts) != 2 || r.Verdicts[0].Criterion != hammer || r.Verdicts[1].Criterion != noText {
		t.Fatalf("not one verdict per criterion, in order: %+v", r.Verdicts)
	}
	return r
}

func TestReviewCriteriaPass(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "shots")
	stub := &stubReviewer{label: "codex:gpt", run: okRun("Here:\n```json\n" + answerJSON([]string{met2, met1}) + "\n```")}
	rec := &recorder{}
	opts := criteriaOptions(t, stub, rec)
	opts.Files = append(opts.Files, filepath.Join(outside, "page.PNG"), filepath.Join(outside, "log.txt"))
	opts.ImageFlag = true
	opts.SystemPrompt = "be strict"
	budget := 1.5
	opts.MaxBudgetUsd = &budget
	r, err := ReviewCriteria(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != OutcomePass || r.Reason != "" || r.Feedback != "" || r.Review.Error != nil {
		t.Errorf("result %+v", r)
	}
	want := []types.CriterionVerdict{
		{Criterion: hammer, Verdict: "met", Saw: "a hammer", Files: []string{"assets/icon.png"}},
		{Criterion: noText, Verdict: "met", Saw: "no letters", Files: []string{"assets/icon.png"}},
	}
	if !reflect.DeepEqual(r.Verdicts, want) {
		t.Errorf("verdicts %+v", r.Verdicts)
	}
	if r.Review.CostUsd != 0.25 || r.Review.DurationMs != 1200 || r.Review.Quality() != types.CostReported {
		t.Errorf("cost %+v", r.Review)
	}

	o := stub.opts
	if !reflect.DeepEqual(o.Images, []string{filepath.Join(opts.Cwd, "assets", "icon.png"), filepath.Join(outside, "page.PNG")}) || !o.ImageFlag {
		t.Errorf("images %q, flag %v", o.Images, o.ImageFlag)
	}
	if !reflect.DeepEqual(o.ReadDirs, []string{outside}) {
		t.Errorf("read dirs %q", o.ReadDirs)
	}
	if o.SystemPrompt != "be strict" || o.MaxBudgetUsd != &budget || o.Cwd != opts.Cwd ||
		!reflect.DeepEqual(o.OutputSchema, prompts.CriteriaReviewOutputSchema) {
		t.Errorf("options %+v", o)
	}
	if !strings.Contains(stub.prompt, "`"+filepath.ToSlash(filepath.Join(outside, "page.PNG"))+"` (image)") {
		t.Errorf("the prompt does not name the outside image:\n%s", stub.prompt)
	}

	kinds := []string{}
	for _, c := range rec.got {
		kinds = append(kinds, c.kind)
	}
	if !reflect.DeepEqual(kinds, []string{"request", "raw", "findings"}) {
		t.Errorf("captures %q", kinds)
	}
	if deref := r.Review.FindingsPath; deref == nil || *deref != ".kalfa/runs/r1/review-findings.txt" {
		t.Errorf("findings path %v", deref)
	}
	if !json.Valid([]byte(rec.content(t, "findings"))) || !strings.Contains(rec.content(t, "findings"), `"saw": "a hammer"`) {
		t.Errorf("findings capture %s", rec.content(t, "findings"))
	}
	// The verdicts must survive being written down.
	data, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(data), `"outcome":"pass"`) || !strings.Contains(string(data), `"verdicts":[{`) {
		t.Errorf("json %s, %v", data, err)
	}
}

func TestReviewCriteriaNeverAsks(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*CriteriaOptions)
		reason string
	}{
		{"a blind reviewer and a .PNG", func(o *CriteriaOptions) { o.CanSee, o.Files = false, []string{"assets/icon.PNG"} }, "reviewer cannot see images"},
		{"no criteria", func(o *CriteriaOptions) { o.Task.Criteria = nil }, "the task has no criteria to review against"},
		{"no files", func(o *CriteriaOptions) { o.Files = nil }, "there are no files to review"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub := &stubReviewer{label: "codex", run: okRun(answerJSON([]string{met1, met2}))}
			opts := criteriaOptions(t, stub, &recorder{})
			c.change(&opts)
			r, err := ReviewCriteria(context.Background(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if stub.calls != 0 {
				t.Errorf("the reviewer was called %d times", stub.calls)
			}
			if r.Outcome != OutcomeBlock || r.Reason != c.reason || len(r.Verdicts) != len(opts.Task.Criteria) {
				t.Errorf("result %+v", r)
			}
		})
	}

	t.Run("a blind reviewer may judge text", func(t *testing.T) {
		stub := &stubReviewer{label: "codex", run: okRun(answerJSON([]string{
			verdictJSON("1", "met", "x", "assets/notes.md"), verdictJSON("2", "met", "x", "assets/notes.md")}))}
		opts := criteriaOptions(t, stub, &recorder{})
		opts.CanSee, opts.Files = false, []string{"assets/notes.md"}
		if r, err := ReviewCriteria(context.Background(), opts); err != nil || r.Outcome != OutcomePass {
			t.Errorf("result %+v, %v", r, err)
		}
	})
}

// Every case leaves the first criterion without a verdict that counts.
func TestReviewCriteriaFailsClosed(t *testing.T) {
	for _, c := range []struct {
		name     string
		verdicts []string
		saw      string
		dropped  int
	}{
		{"cannot tell", []string{verdictJSON("1", "cannot tell", "too dark", "assets/icon.png")}, "too dark", 0},
		{"a missing verdict", nil, "gave no verdict", 0},
		{"a file that was not given", []string{verdictJSON("1", "met", "x", "assets/icon.png", "assets/other.png")}, "`assets/other.png`, which the reviewer was not given", 1},
		{"an unknown word", []string{verdictJSON("1", "mostly met", "x", "assets/icon.png")}, "`mostly met` is not a verdict", 1},
		{"no file", []string{verdictJSON("1", "met", "x")}, "names no file", 1},
		{"a blank file", []string{verdictJSON("1", "met", "x", " ")}, "names no file", 1},
		{"cannot tell without a file keeps its reason", []string{verdictJSON("1", "cannot tell", "it would not open")}, "it would not open", 1},
		{"an unknown number", []string{verdictJSON("3", "met", "x", "assets/icon.png"), verdictJSON("0", "met", "x", "assets/icon.png")}, "gave no verdict", 2},
		{"contradicting verdicts", []string{met1, verdictJSON("1", "not met", "x", "assets/icon.png")}, "contradicting", 2},
		{"a contradiction whose other half would be dropped", []string{verdictJSON("1", "not met", "x", "elsewhere.png"), met1}, "contradicting", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := reviewCriteria(t, answerJSON(append(c.verdicts, met2)))
			if r.Outcome != OutcomeBlock || !strings.Contains(r.Reason, `1. "`+hammer+`"`) || strings.Contains(r.Reason, noText) {
				t.Errorf("outcome %q, reason %q", r.Outcome, r.Reason)
			}
			if v := r.Verdicts[0]; v.Verdict != types.VerdictCannotTell || !strings.Contains(v.Saw, c.saw) || v.Files == nil {
				t.Errorf("verdict %+v", v)
			}
			if r.Verdicts[1].Verdict != types.VerdictMet {
				t.Errorf("the other criterion lost its verdict: %+v", r.Verdicts[1])
			}
			if len(r.Dropped) != c.dropped {
				t.Errorf("dropped %+v", r.Dropped)
			}
			for _, d := range r.Dropped {
				if d.Reason == "" {
					t.Errorf("dropped without a reason: %+v", d)
				}
			}
			if r.Review.Error != nil {
				t.Errorf("error %q", *r.Review.Error)
			}
		})
	}

	t.Run("cannot tell outweighs not met", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{verdictJSON("1", "not met", "x", "assets/icon.png")}))
		if r.Outcome != OutcomeBlock || r.Feedback != "" {
			t.Errorf("result %+v", r)
		}
	})
	t.Run("the same verdict twice counts once", func(t *testing.T) {
		if r := reviewCriteria(t, answerJSON([]string{met1, met1, met2})); r.Outcome != OutcomePass || len(r.Dropped) != 1 {
			t.Errorf("result %+v", r)
		}
	})
	t.Run("paths are compared as a diff review's are", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{verdictJSON("1", "met", "x", "`./Assets/icon.png:3`"), met2}))
		if r.Outcome != OutcomePass {
			t.Errorf("result %+v", r)
		}
	})
}

func findingJSON(severity, file, claim string) string {
	return `{"severity":"` + severity + `","summary":"a smudge","file":"` + file + `","line":null,"suggestion":null,"claim":"` + claim + `"}`
}

func TestReviewCriteriaRetry(t *testing.T) {
	t.Run("not met", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{verdictJSON("1", "not met", "it is a spoon", "assets/icon.png"), met2}))
		if r.Outcome != OutcomeRetry || !strings.Contains(r.Reason, hammer) {
			t.Errorf("outcome %q, reason %q", r.Outcome, r.Reason)
		}
		if !strings.Contains(r.Feedback, `"`+hammer+`"`) || !strings.Contains(r.Feedback, "it is a spoon") || strings.Contains(r.Feedback, noText) {
			t.Errorf("feedback %q", r.Feedback)
		}
	})
	t.Run("all met with a blocking finding", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{met1, met2}, findingJSON("major", "assets/icon.png", "file_changed")))
		if r.Outcome != OutcomeRetry || len(r.Review.Blocking) != 1 || !strings.Contains(r.Feedback, "a smudge") {
			t.Errorf("result %+v", r)
		}
	})
	t.Run("a finding below the threshold does not block", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{met1, met2}, findingJSON("minor", "assets/icon.png", "file_changed")))
		if r.Outcome != OutcomePass || len(r.Review.Findings) != 1 {
			t.Errorf("result %+v", r)
		}
	})
	// Policy.VerifyReviewClaims is false throughout these tests.
	t.Run("a finding about a file that was not given is discarded", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{met1, met2}, findingJSON("blocker", "src/main.go", "file_changed")))
		if r.Outcome != OutcomePass || len(r.Review.Discarded) != 1 {
			t.Fatalf("result %+v", r)
		}
		if reason := *r.Review.Discarded[0].Check.Reason; reason != "is about `src/main.go`, which the reviewer was not given (2 file(s) given)" {
			t.Errorf("reason %q", reason)
		}
	})
	t.Run("a finding that a file is missing stands", func(t *testing.T) {
		r := reviewCriteria(t, answerJSON([]string{met1, met2}, findingJSON("blocker", "assets/small.png", "other")))
		if r.Outcome != OutcomeRetry {
			t.Errorf("result %+v", r)
		}
	})
}

func TestReviewCriteriaScreenshots(t *testing.T) {
	shot := filepath.Join(t.TempDir(), "review.png")
	named := filepath.ToSlash(shot)
	other := filepath.ToSlash(filepath.Join(filepath.Dir(shot), "settings.png"))
	ask := func(t *testing.T, file string) (CriteriaResult, *stubReviewer) {
		t.Helper()
		stub := &stubReviewer{label: "codex", run: okRun(answerJSON([]string{met1, met2}, findingJSON("major", file, "file_changed")))}
		opts := criteriaOptions(t, stub, &recorder{})
		opts.Files = append([]string{shot}, opts.Files...)
		opts.Screenshots = []prompts.Screenshot{prompts.NewScreenshot("screens", shot)}
		r, err := ReviewCriteria(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		return r, stub
	}

	t.Run("a finding about a given screenshot stands and blocks", func(t *testing.T) {
		r, stub := ask(t, named)
		if r.Outcome != OutcomeRetry || len(r.Review.Blocking) != 1 || len(r.Review.Discarded) != 0 {
			t.Errorf("result %+v", r)
		}
		line := "- `" + named + "` (image; screenshot of page \"review\", from gate \"screens\")\n"
		if strings.Count(stub.prompt, named) != 1 || !strings.Contains(stub.prompt, line) {
			t.Errorf("the prompt does not list the screenshot once:\n%s", stub.prompt)
		}
		if len(stub.opts.Images) != 2 || stub.opts.Images[0] != shot {
			t.Errorf("images %q", stub.opts.Images)
		}
	})
	t.Run("a finding about an image that was not given is discarded", func(t *testing.T) {
		r, _ := ask(t, other)
		if r.Outcome != OutcomePass || len(r.Review.Blocking) != 0 || len(r.Review.Discarded) != 1 {
			t.Errorf("result %+v", r)
		}
	})
}

func TestReviewCriteriaErrors(t *testing.T) {
	good := answerJSON([]string{met1, met2})
	message, yes, note := "codex exited 1", true, "its written answer used"
	for _, c := range []struct {
		name string
		run  types.AgentRun
		want string
	}{
		{"prose", okRun("Looks good to me."), "unparseable output: Looks good"},
		{"only findings", okRun(`{"findings":[]}`), "unparseable"},
		{"only criteria", okRun(`{"criteria":[` + met1 + `,` + met2 + `]}`), "unparseable"},
		{"a criterion that is not a number", okRun(answerJSON([]string{verdictJSON(`"one"`, "met", "x", "assets/icon.png")})), "unparseable"},
		{"a failed run", types.AgentRun{Text: good, Error: &message}, message},
		{"a failed run without a message", types.AgentRun{Text: good}, "reviewer failed"},
		{"a budget stop", types.AgentRun{Text: good, Ok: true, BudgetExceeded: &yes, Note: &note, CostUsd: 2}, "stopped at its budget: " + note},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := func() CriteriaResult {
				r, err := ReviewCriteria(context.Background(), criteriaOptions(t, &stubReviewer{label: "codex", run: c.run}, &recorder{}))
				if err != nil {
					t.Fatal(err)
				}
				return r
			}()
			if r.Review.Error == nil || !strings.Contains(*r.Review.Error, c.want) {
				t.Errorf("error %v", r.Review.Error)
			}
			if r.Outcome != OutcomeBlock || r.Reason == "" || len(r.Verdicts) != 2 || r.Verdicts[0].Verdict != types.VerdictCannotTell {
				t.Errorf("result %+v", r)
			}
			if r.Review.CostUsd != c.run.CostUsd {
				t.Errorf("cost %v", r.Review.CostUsd)
			}
		})
	}

	t.Run("a provider pause is returned as is", func(t *testing.T) {
		paused := &agents.ProviderPaused{Message: "usage limit"}
		r, err := ReviewCriteria(context.Background(), criteriaOptions(t, &stubReviewer{label: "codex", err: paused}, &recorder{}))
		var got *agents.ProviderPaused
		if !errors.As(err, &got) || got != paused || r.Outcome == OutcomePass {
			t.Errorf("result %+v, %v", r, err)
		}
	})
}
