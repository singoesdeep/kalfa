package board

import (
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

func verdict(criterion, verdict, saw string) state.CriterionRecord {
	return state.CriterionRecord{CriterionVerdict: types.CriterionVerdict{Criterion: criterion, Verdict: verdict, Saw: saw}}
}

// productRun has T1 done and T2 blocked, both products, T2 with these verdicts.
func productRun(blocked ...state.CriterionRecord) *state.RunRecord {
	run := baseRun()
	t1, _ := run.Tasks.Get("T1")
	t1.Kind, t1.Checked = ptr("document"), ptr(state.CheckedByReview)
	t1.Criteria = []state.CriterionRecord{verdict("a newcomer\ncan follow it", types.VerdictMet, "clear\n\n## steps")}
	t1.Products = []string{"docs/ops.md", "img/a b(1).png"}
	t2, _ := run.Tasks.Get("T2")
	t2.Kind, t2.Criteria = ptr("asset"), blocked
	return run
}

func TestBoardListsVerdictsAndProducts(t *testing.T) {
	run := productRun(verdict("reads as a hammer", types.VerdictNotMet, "a spoon"), verdict("two colours", types.VerdictCannotTell, ""))
	board := RenderBoard(basePlan(t), run)
	contains(t, board, "T1: Limiter | done, reviewed, not tested |")
	contains(t, board, "## Reviewed, not tested\n")
	contains(t, board, "### T1: Limiter\n\n"+
		"- **met**: a newcomer can follow it — clear ## steps\n"+
		"- Product: [`docs/ops.md`](docs/ops.md)\n"+
		"- Product: [`img/a b(1).png`](img/a%20b%281%29.png)\n\n"+
		"1 task reviewed against criteria; taste and truth beyond the criteria are not verified.\n")
	contains(t, board, "T2: Wire it up | blocked |")
	contains(t, board, "- **Criteria, at the last review:**\n"+
		"  - **not met**: reads as a hammer — a spoon\n"+
		"  - **cannot tell**: two colours\n")

	plain := RenderBoardPlain(basePlan(t), run, PlainOptions{})
	contains(t, plain, "[reviewed, not tested]  Limiter\n"+
		"        met: a newcomer can follow it — clear ## steps\n"+
		"        product: docs/ops.md\n"+
		"        product: img/a b(1).png\n")
	contains(t, plain, "Wire it up\n"+
		"        not met: reads as a hammer — a spoon\n"+
		"        cannot tell: two colours\n")
	if n := strings.Count(plain, "reviewed"); n != 1 {
		t.Errorf("%d tasks are called reviewed, want T1 only:\n%s", n, plain)
	}
}

func TestBoardDoesNotCallAnUnjudgedProductReviewed(t *testing.T) {
	run := productRun()
	t1, _ := run.Tasks.Get("T1")
	t1.Kind, t1.Checked, t1.Criteria, t1.Products = nil, nil, nil, nil
	for name, text := range map[string]string{
		"TASKS.md": RenderBoard(basePlan(t), run), "status": RenderBoardPlain(basePlan(t), run, PlainOptions{}),
	} {
		t.Run(name, func(t *testing.T) {
			contains(t, text, "Wire it up")
			for _, claim := range []string{"eviewed", "last review", "Criteria"} {
				notContains(t, text, claim)
			}
		})
	}
}
