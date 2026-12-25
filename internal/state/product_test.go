package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/types"
)

// What a non-build task adds to the record is read back as it was written,
// and a build task's record has none of its keys.
func TestStoreProductFields(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, "run")
	must(t, s.AddAttempt("T1", AttemptRecord{Attempt: 1, Outcome: OutcomePassed, Producer: ptr("codex:gpt-5")}))
	must(t, s.SetStatus("T1", TaskDone, func(r *TaskRecord) {
		r.Kind, r.Checked, r.Products = ptr("asset"), ptr(CheckedByReview), []string{"img/a.png"}
		r.Criteria = []CriterionRecord{
			{CriterionVerdict: types.CriterionVerdict{Criterion: "c", Verdict: types.VerdictMet, Saw: "a hammer", Files: []string{"img/a.png"}}},
			{CriterionVerdict: types.CriterionVerdict{Criterion: "d", Verdict: types.VerdictCannotTell}},
		}
	}))
	must(t, s.AddAttempt("T2", AttemptRecord{Attempt: 1, Outcome: OutcomePassed}))
	must(t, s.SetStatus("T2", TaskDone, nil))

	path := filepath.Join(dir, ".kalfa", "state.json")
	text, err := os.ReadFile(path)
	must(t, err)
	product, build, _ := strings.Cut(string(text), `"T2": {`)
	for _, key := range []string{"kind", "checked", "criteria", "products", "producer"} {
		if !strings.Contains(product, `"`+key+`":`) || strings.Contains(build, `"`+key+`":`) {
			t.Errorf("%s: want it on T1 only:\n%s", key, text)
		}
	}

	again := openStore(t, dir, "run")
	got := again.Task("T1")
	if *got.Kind != "asset" || *got.Checked != "reviewed, not tested" || *got.Attempts[0].Producer != "codex:gpt-5" ||
		!reflect.DeepEqual(got.Products, []string{"img/a.png"}) || len(got.Criteria) != 2 ||
		got.Criteria[0].Saw != "a hammer" || got.Criteria[1].Files == nil {
		t.Errorf("read back %+v", got)
	}
	must(t, again.SetStatus("T1", TaskDone, nil))
	rewritten, err := os.ReadFile(path)
	must(t, err)
	// Reopening adds an empty replans list; the task is as it was.
	_, before, _ := strings.Cut(product, `"T1": {`)
	_, after, _ := strings.Cut(string(rewritten), `"T1": {`)
	if !strings.HasPrefix(after, before) {
		t.Errorf("a second write changed the task:\n%s\nwas\n%s", after, before)
	}
}

func TestStoreCriteriaKeepUnknownKeysAndRefuseWrongTypes(t *testing.T) {
	record := func(criterion any) map[string]any {
		return with(legacyState(), "tasks", map[string]any{"T1": map[string]any{
			"id": "T1", "status": "done", "criteria": []any{criterion}}})
	}
	loaded, err := ParseState(record(map[string]any{
		"criterion": "c", "verdict": "met", "saw": "s", "files": []any{}, "confidence": 0.5}), "state.json")
	must(t, err)
	text, err := loaded.Record.Stringify()
	must(t, err)
	if want := `{"criterion":"c","verdict":"met","saw":"s","files":[],"confidence":0.5}`; !strings.Contains(text, want) {
		t.Errorf("%s lacks %s", text, want)
	}
	_, err = ParseState(record(map[string]any{"criterion": "c", "verdict": 1.0}), "state.json")
	if err == nil || !strings.Contains(err.Error(), "tasks.T1.criteria.0.verdict") {
		t.Errorf("err = %v", err)
	}
}
