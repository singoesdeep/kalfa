package review

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
)

const shotDir = ".kalfa/runs/r1/artifacts/T3/1/gates/screens/outputs/"

// shotAt is a screenshot recorded at rel under checkout, and written there
// unless it is gone.
func shotAt(t *testing.T, checkout, rel string, gone bool) prompts.Screenshot {
	t.Helper()
	if !gone {
		write(t, checkout, rel, "png")
	}
	s := prompts.NewScreenshot("screens", filepath.Join(checkout, filepath.FromSlash(rel)))
	s.Artifact = rel
	return s
}

func reviewWith(t *testing.T, stub *stubReviewer, over func(*ReviewOptions)) (types.ReviewResult, *recorder) {
	t.Helper()
	rec := &recorder{}
	opts := baseOptions(newReviewRepo(t), stub, rec)
	over(&opts)
	r, err := ReviewTask(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return r, rec
}

func answer(t *testing.T, claim, file string) types.AgentRun {
	t.Helper()
	text, err := json.Marshal(map[string]any{"findings": []any{map[string]any{
		"severity": "blocker", "summary": "the panes overlap", "file": file, "line": nil, "suggestion": nil, "claim": claim}}})
	if err != nil {
		t.Fatal(err)
	}
	return okRun(string(text))
}

func TestReviewTaskGivesScreenshotsOnlyToAReviewerThatSees(t *testing.T) {
	shot := shotAt(t, t.TempDir(), shotDir+"review.png", false)
	for _, canSee := range []bool{true, false} {
		stub := &stubReviewer{label: "codex", run: okRun(`{"findings":[]}`)}
		reviewWith(t, stub, func(o *ReviewOptions) {
			o.Screenshots, o.CanSee, o.ImageFlag = []prompts.Screenshot{shot}, canSee, true
		})
		if canSee {
			if !reflect.DeepEqual(stub.opts.Images, []string{filepath.FromSlash(shot.Path)}) || !stub.opts.ImageFlag {
				t.Errorf("images = %v, flag %v", stub.opts.Images, stub.opts.ImageFlag)
			}
			if !strings.Contains(stub.prompt, shot.Path) {
				t.Error("the prompt does not name the screenshot")
			}
		} else {
			if stub.opts.Images != nil || stub.opts.ImageFlag {
				t.Errorf("a reviewer that cannot see got %v, flag %v", stub.opts.Images, stub.opts.ImageFlag)
			}
			if !strings.Contains(stub.prompt, "could not see") {
				t.Error("the prompt does not say so")
			}
		}
	}

	stub := &stubReviewer{label: "codex", run: okRun(`{"findings":[]}`)}
	var opts ReviewOptions
	reviewWith(t, stub, func(o *ReviewOptions) { o.CanSee, o.ImageFlag = true, true; opts = *o })
	want := prompts.ReviewPrompt(opts.Task, opts.GateCommands, "", []prompts.TaskRef{}, InlineDiff(opts.Cwd, nil))
	if stub.prompt != want || stub.opts.Images != nil || stub.opts.ImageFlag {
		t.Error("a review without screenshots is not the plain one")
	}
}

func TestReviewTaskScreenshotClaims(t *testing.T) {
	checkout := t.TempDir()
	review := shotAt(t, checkout, shotDir+"wide/review.png", false)
	narrow := shotAt(t, checkout, shotDir+"narrow/review.png", false)
	home := shotAt(t, checkout, shotDir+"home.png", false)
	// Another image of the same name is still there.
	gone := shotAt(t, checkout, shotDir+"gone/home.png", true)
	shots := []prompts.Screenshot{review, narrow, home, gone}

	for name, c := range map[string]struct {
		claim, file string
		changed     []string
		// The file it is reported with; the given one when empty.
		want   string
		status string
		blind  bool
	}{
		"the path it was given":          {file: review.Path, want: review.Artifact, status: "supported"},
		"quoted, with a line":            {file: "`" + review.Path + ":3`", want: review.Artifact, status: "supported"},
		"the native spelling":            {file: filepath.FromSlash(review.Path), want: review.Artifact, status: "supported"},
		"another spelling of the root":   {file: "/c/elsewhere/" + review.Artifact, want: review.Artifact, status: "supported"},
		"the end of the path":            {file: "narrow/review.png", want: narrow.Artifact, status: "supported"},
		"an end that fits two":           {file: "review.png", status: "supported"},
		"not labelled a change":          {claim: "other", file: review.Path, want: review.Artifact, status: "unverifiable"},
		"a deleted image":                {file: gone.Path, want: gone.Artifact, status: "unsupported"},
		"a file nobody was given":        {file: "src/config.ts", status: "unsupported"},
		"a directory of the checkout":    {file: filepath.ToSlash(checkout) + "/", status: "unsupported"},
		"a changed file of the same end": {file: "narrow/review.png", changed: []string{"web/narrow/review.png"}, status: "supported"},
		"a repository file of that name": {claim: "other", file: "web/home.png", status: "unverifiable"},
		"a reviewer that saw nothing":    {file: review.Path, status: "unsupported", blind: true},
	} {
		t.Run(name, func(t *testing.T) {
			if c.claim == "" {
				c.claim = "file_changed"
			}
			if c.want == "" {
				c.want = c.file
			}
			stub := &stubReviewer{label: "codex", run: answer(t, c.claim, c.file)}
			r, rec := reviewWith(t, stub, func(o *ReviewOptions) {
				o.Screenshots, o.CanSee = shots, !c.blind
				o.ChangedFiles = append([]string{"src/app.ts"}, c.changed...)
			})
			f := r.Findings[0]
			if *f.File != c.want || f.Check.Status != c.status {
				t.Fatalf("file %q, check %+v; want %q, %s", *f.File, *f.Check, c.want, c.status)
			}
			kept, dropped := r.Blocking, r.Discarded
			if c.status == "unsupported" {
				kept, dropped = dropped, kept
			}
			if len(kept) != 1 || len(dropped) != 0 || *kept[0].File != c.want {
				t.Errorf("blocking %+v, discarded %+v", r.Blocking, r.Discarded)
			}
			if c.want == review.Artifact && c.status == "supported" && !strings.Contains(*f.Check.Reason, "a screenshot the reviewer was given") {
				t.Errorf("reason = %q", *f.Check.Reason)
			}
			if !strings.Contains(rec.content(t, "findings"), `"file": "`+c.want+`"`) && c.want != c.file {
				t.Errorf("captured:\n%s", rec.content(t, "findings"))
			}
		})
	}

	t.Run("cited the same with the check off", func(t *testing.T) {
		stub := &stubReviewer{label: "codex", run: answer(t, "file_changed", review.Path)}
		r, _ := reviewWith(t, stub, func(o *ReviewOptions) { o.Screenshots, o.CanSee = shots, true })
		if f := r.Blocking[0]; *f.File != review.Artifact || f.Check != nil {
			t.Errorf("finding = %+v", f)
		}
	})
}
