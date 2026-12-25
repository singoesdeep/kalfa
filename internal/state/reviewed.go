package state

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// What every report says about a task that was judged by a reviewer against
// criteria and by no test (docs/BEYOND-TESTS.md B5). It is here so that the
// board, the status, the run's last lines and the chain and queue reports
// cannot word it differently.

// RoundReviewed is a done task of a round that no test stands behind.
type RoundReviewed struct {
	TaskID string `json:"taskId"`
	// Title is empty when the plan the round ended on could not be read.
	Title    string            `json:"title,omitempty"`
	Kind     string            `json:"kind"`
	Criteria []CriterionRecord `json:"criteria,omitempty"`
	Products []string          `json:"products,omitempty"`
}

// ReviewedOnly reports whether the task is done and was reviewed, not tested.
// Checked decides, not Kind: a task that blocked as a product and was then
// rewritten by hand as a build task keeps its old kind in the record.
func (t *TaskRecord) ReviewedOnly() bool {
	return t != nil && t.Status == TaskDone && t.Checked != nil && *t.Checked != ""
}

// ReviewedCount is how many of the run's tasks are done and were reviewed,
// not tested.
func (r *RunRecord) ReviewedCount() int {
	n := 0
	for _, t := range r.Tasks.Values() {
		if t.ReviewedOnly() {
			n++
		}
	}
	return n
}

// ReviewedCount is the same count over the chain's rounds.
func (c ChainState) ReviewedCount() int {
	n := 0
	for _, round := range c.Runs {
		n += len(round.Reviewed)
	}
	return n
}

// ReviewedSummary is the sentence a report with n such tasks carries, or ""
// for none.
func ReviewedSummary(n int) string {
	if n <= 0 {
		return ""
	}
	tasks := " tasks"
	if n == 1 {
		tasks = " task"
	}
	return strconv.Itoa(n) + tasks + " reviewed against criteria; taste and truth beyond the criteria are not verified."
}

// OneLine is text an agent wrote, on one line: runs of white space and
// control characters become one space.
func OneLine(text string) string {
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return jsstr.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// CriterionLines is one line per criterion: its verdict, the criterion, and
// what the reviewer saw. emphasis goes around the verdict, "**" in Markdown.
func CriterionLines(criteria []CriterionRecord, emphasis string) []string {
	lines := make([]string, 0, len(criteria))
	for _, c := range criteria {
		line := emphasis + OneLine(c.Verdict) + emphasis + ": " + OneLine(c.Criterion)
		if saw := OneLine(c.Saw); saw != "" {
			line += " — " + saw
		}
		lines = append(lines, line)
	}
	return lines
}

// CodeSpan is text as a Markdown code span, whatever backticks it has.
func CodeSpan(text string) string {
	text = OneLine(text)
	if !strings.Contains(text, "`") {
		return "`" + text + "`"
	}
	fence := "``"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + " " + text + " " + fence
}
