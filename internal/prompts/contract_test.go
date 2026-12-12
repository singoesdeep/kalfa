package prompts

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
)

// testTask is TaskSchema.parse({id, title, details, acceptance, files}):
// deps defaulted to [].
var testTask = plan.Task{
	ID:         "T1",
	Title:      "Add rate limiting",
	Details:    "Limit the webhook dispatcher to 10 rps.",
	Deps:       []string{},
	Files:      []string{"src/dispatch.ts"},
	Acceptance: []string{"Requests over the limit get 429", "Limit is configurable"},
}

func assertMatch(t *testing.T, s, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(s) {
		t.Errorf("expected text to match /%s/:\n%s", pattern, s)
	}
}

func assertNoMatch(t *testing.T, s, pattern string) {
	t.Helper()
	if regexp.MustCompile(pattern).MatchString(s) {
		t.Errorf("expected text not to match /%s/:\n%s", pattern, s)
	}
}

func assertContains(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Errorf("expected text to contain %q:\n%s", sub, s)
	}
}

func assertNotContains(t *testing.T, s, sub string) {
	t.Helper()
	if strings.Contains(s, sub) {
		t.Errorf("expected text not to contain %q:\n%s", sub, s)
	}
}

func gate(source, detail string) types.Feedback {
	return types.Feedback{Kind: "gate", Source: source, Detail: detail}
}

// These assertions are the product, not boilerplate. The contract is the
// only thing standing between an unattended run and a worker that stops to
// ask.
func TestAutonomyContract(t *testing.T) {
	t.Run("forbids questions", func(t *testing.T) {
		assertMatch(t, AutonomyContract, `NEVER ask a question`)
	})

	t.Run("gives ambiguity a destination other than the human", func(t *testing.T) {
		assertMatch(t, AutonomyContract, `Architecture Decision Record`)
		assertMatch(t, AutonomyContract, `Writing the record IS the approval process`)
	})

	t.Run("restricts blocking to irreversible actions, and says so explicitly", func(t *testing.T) {
		assertMatch(t, AutonomyContract, `IRREVERSIBLE`)
		assertMatch(t, AutonomyContract, `Ambiguous requirements are NOT blockers`)
	})

	t.Run("forbids the obvious way to make gates pass", func(t *testing.T) {
		assertMatch(t, AutonomyContract, `Do not disable, skip, weaken, or delete a test`)
	})

	t.Run("requires a bug fix to carry a regression test on the real code path", func(t *testing.T) {
		assertMatch(t, AutonomyContract, `fails before the fix and passes after it`)
		assertMatch(t, AutonomyContract, `real code path the bug lives on`)
		assertMatch(t, AutonomyContract, `not a helper in isolation or a copy\s+of the logic`)
	})

	t.Run("keeps its numbered rules sequential, with the report rule last", func(t *testing.T) {
		var numbers []int
		for _, m := range regexp.MustCompile(`(?m)^(\d+)\. `).FindAllStringSubmatch(AutonomyContract, -1) {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatal(err)
			}
			numbers = append(numbers, n)
		}
		for i, n := range numbers {
			if n != i+1 {
				t.Fatalf("rule numbers %v are not 1..%d", numbers, len(numbers))
			}
		}
		assertMatch(t, AutonomyContract, `(?m)^`+strconv.Itoa(len(numbers))+`\. YOUR FINAL MESSAGE IS A REPORT`)
	})
}

func TestTaskPrompt(t *testing.T) {
	t.Run("carries acceptance criteria and gate commands", func(t *testing.T) {
		prompt := TaskPrompt(testTask, []string{"npm test"}, nil, "")
		assertContains(t, prompt, "Requests over the limit get 429")
		assertContains(t, prompt, "npm test")
		assertContains(t, prompt, "src/dispatch.ts")
	})

	t.Run("says so when no gates are configured, rather than implying none ran", func(t *testing.T) {
		assertContains(t, TaskPrompt(testTask, []string{}, nil, ""), "None configured")
	})
}

// Continuity is the whole answer to "what happens when context fills": it
// never does, because nothing accumulates. The price is that each task is
// amnesiac, so the durable artifacts have to be handed over explicitly.
func TestContinuityBetweenTasks(t *testing.T) {
	t.Run("tells the first task it is the first", func(t *testing.T) {
		assertContains(t, TaskPrompt(testTask, []string{}, []TaskRef{}, ""), "this is the first task")
	})

	t.Run("lists what already landed, so a task can find its predecessors", func(t *testing.T) {
		prompt := TaskPrompt(testTask, []string{}, []TaskRef{
			{ID: "T0", Title: "Add the config loader"},
			{ID: "T1", Title: "Wire it into startup"},
		}, "")
		assertContains(t, prompt, "T0: Add the config loader")
		assertContains(t, prompt, "T1: Wire it into startup")
	})

	t.Run("is explicit that the agent has no memory of them", func(t *testing.T) {
		prompt := TaskPrompt(testTask, []string{}, []TaskRef{{ID: "T0", Title: "earlier"}}, "")
		assertMatch(t, prompt, `NO memory`)
		assertMatch(t, prompt, `git log`)
	})

	t.Run("points every task at the ADR index, which stays small as records pile up", func(t *testing.T) {
		prompt := TaskPrompt(testTask, []string{}, []TaskRef{}, "")
		assertMatch(t, prompt, `Read .docs/adr/README\.md. before you start`)
		assertMatch(t, prompt, `supersede it explicitly`)
	})

	t.Run("carries the ADR instructions when given them", func(t *testing.T) {
		prompt := TaskPrompt(testTask, []string{}, []TaskRef{}, "WRITE-ADR-HERE")
		assertContains(t, prompt, "## Recording decisions")
		assertContains(t, prompt, "WRITE-ADR-HERE")
	})
}

func TestRetryPrompt(t *testing.T) {
	t.Run("quotes failure output verbatim inside a fence", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 2, []types.Feedback{gate("typecheck", "TS2345: Argument of type 'string'")}, nil, nil, "")
		assertContains(t, prompt, "TS2345: Argument of type 'string'")
		assertContains(t, prompt, "Failed gate: typecheck")
		assertContains(t, prompt, "attempt 2")
	})

	t.Run("tells the worker to fix in place rather than restart", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 2, []types.Feedback{{Kind: "agent", Source: "claude", Detail: "boom"}}, nil, nil, "")
		assertMatch(t, prompt, `(?i)fix it in place`)
		assertMatch(t, prompt, `(?i)do not start over`)
	})

	t.Run("points the amnesiac retry at the working tree, its only record", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 2, []types.Feedback{gate("test", "x")}, nil, nil, "")
		assertMatch(t, prompt, `NO memory of it`)
		assertMatch(t, prompt, `git diff HEAD`)
		assertMatch(t, prompt, `stopped halfway`)
	})

	t.Run("repeats the no-weakening rule where it is most likely to be broken", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 3, []types.Feedback{gate("test", "1 failing")}, nil, nil, "")
		assertMatch(t, prompt, `Do not weaken or delete tests`)
	})
}

func TestReviewPrompt(t *testing.T) {
	t.Run("asks for cheating specifically, not just correctness", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{"npm test"}, "", nil, nil)
		assertMatch(t, prompt, `Cheating`)
		assertMatch(t, prompt, `tests deleted, assertions weakened`)
	})

	t.Run("treats a regression test that survives reverting the fix as a finding", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{"npm test"}, "", nil, nil)
		assertMatch(t, prompt, `regression test that would still pass if the fix were\s+reverted is a\s+finding`)
		assertMatch(t, prompt, `real code path the bug lives on`)
	})

	t.Run("tells the reviewer not to re-report what the gates already cover", func(t *testing.T) {
		assertMatch(t, ReviewPrompt(testTask, []string{"npm test"}, "", nil, nil), `(?i)do not re-report`)
	})

	t.Run("states that no findings is an acceptable answer", func(t *testing.T) {
		assertMatch(t, ReviewPrompt(testTask, []string{}, "", nil, nil), `empty[\s\S]*findings array is the correct answer`)
	})
}

// Reproduced twice in live runs: asked to review a correct fix for a failing
// test, the reviewer reported as a blocker that the test file had been
// weakened — when git showed it untouched.
func TestReviewPromptGuardsAgainstFabricatedCheatingFindings(t *testing.T) {
	t.Run("requires the file to be confirmed present in the diff first", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{}, "", nil, nil)
		assertMatch(t, prompt, `git diff HEAD --name-only`)
		assertMatch(t, prompt, `If it is not there, that file was NOT touched`)
	})

	t.Run("requires the offending line to be quoted", func(t *testing.T) {
		assertMatch(t, ReviewPrompt(testTask, []string{}, "", nil, nil), `Quote the offending line from the diff`)
	})

	t.Run("states the cost of getting it wrong, not just the rule", func(t *testing.T) {
		assertMatch(t, ReviewPrompt(testTask, []string{}, "", nil, nil), `fabricated\s+blocker throws away correct work`)
	})

	// The schema carries `claim` as a bare nullable string, so the prompt is
	// the only place the two accepted values are stated.
	t.Run("names both claim labels, since the schema no longer constrains them", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{}, "", nil, nil)
		assertContains(t, prompt, `"file_changed"`)
		assertContains(t, prompt, `"other"`)
	})

	t.Run("says what the check does with a file_changed claim, so the label means something", func(t *testing.T) {
		assertMatch(t, ReviewPrompt(testTask, []string{}, "", nil, nil), `discards it if the file is\s+not there`)
	})
}

// Attempt 3 used to know only about attempt 2, so a worker could oscillate
// between two mistakes.
func TestRetryHistory(t *testing.T) {
	prior := []PriorAttempt{
		{Attempt: 1, Feedback: []types.Feedback{gate("typecheck", "TS2345: bad arg\nmore noise")}},
		{Attempt: 2, Feedback: []types.Feedback{{Kind: "review", Source: "codex", Detail: "[major] race condition"}}},
	}

	t.Run("lists every earlier failure, not just the most recent", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 3, []types.Feedback{gate("test", "boom")}, prior, nil, "")
		assertContains(t, prompt, "attempt 1 failed on")
		assertContains(t, prompt, "TS2345: bad arg")
		assertContains(t, prompt, "attempt 2 failed on")
		assertContains(t, prompt, "race condition")
	})

	t.Run("summarises history to one line each, keeping only the current failure in full", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 3, []types.Feedback{gate("test", "boom")}, prior, nil, "")
		// The noise from attempt 1 is dropped; only its first line survives.
		assertNotContains(t, prompt, "more noise")
		assertContains(t, prompt, "boom")
	})

	t.Run("names the failure mode it exists to prevent", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 3, []types.Feedback{gate("test", "x")}, prior, nil, "")
		assertMatch(t, prompt, `Try a different approach rather than the same one more carefully`)
	})

	t.Run("omits the section entirely on the first retry, when there is no history", func(t *testing.T) {
		prompt := RetryPrompt(testTask, 2, []types.Feedback{gate("test", "x")}, nil, nil, "")
		assertNotContains(t, prompt, "Already tried and failed")
	})
}

// The reviewer sees a diff and nothing else, so it cannot normally tell that
// a locally fine change has painted a later task into a corner.
func TestReviewPromptUpcomingPlanContext(t *testing.T) {
	upcoming := []TaskRef{
		{ID: "T7", Title: "Add per-tenant quotas"},
		{ID: "T8", Title: "Expose the limiter over HTTP"},
	}

	t.Run("names what is still to come", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{}, "", upcoming, nil)
		assertContains(t, prompt, "T7: Add per-tenant quotas")
		assertContains(t, prompt, "T8: Expose the limiter over HTTP")
	})

	t.Run("forbids demanding future work now, which would be scope creep", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{}, "", upcoming, nil)
		assertMatch(t, prompt, `context, not scope`)
		assertMatch(t, prompt, `Do NOT ask for any of it to be implemented`)
	})

	t.Run("sets a high bar: impossible or much harder, not merely unimplemented", func(t *testing.T) {
		prompt := ReviewPrompt(testTask, []string{}, "", upcoming, nil)
		assertMatch(t, prompt, `actively makes one of them impossible or\s+much harder`)
	})

	t.Run("omits the section on the last task, where nothing follows", func(t *testing.T) {
		assertNotContains(t, ReviewPrompt(testTask, []string{}, "", []TaskRef{}, nil), "Still to come")
	})
}

// A retry is a fresh session with no memory, so it needs the specification
// as much as the first attempt does.
func TestRetryPromptCarriesTheWholeTaskNotJustTheFailure(t *testing.T) {
	prompt := RetryPrompt(
		testTask,
		2,
		[]types.Feedback{gate("test", "boom")},
		[]PriorAttempt{},
		[]string{"npm test"},
		"ADR-INSTRUCTIONS-HERE",
	)

	t.Run("repeats the task details", func(t *testing.T) {
		assertContains(t, prompt, "Limit the webhook dispatcher to 10 rps.")
	})

	t.Run("repeats the acceptance criteria it will be judged against", func(t *testing.T) {
		assertContains(t, prompt, "Requests over the limit get 429")
		assertContains(t, prompt, "Limit is configurable")
	})

	t.Run("repeats the verification commands", func(t *testing.T) {
		assertContains(t, prompt, "npm test")
	})

	t.Run("carries the decision-record format, which the retry has never seen", func(t *testing.T) {
		assertContains(t, prompt, "ADR-INSTRUCTIONS-HERE")
	})

	t.Run("still leads with the failure framing rather than reading as a fresh task", func(t *testing.T) {
		assertContains(t, prompt, "attempt 2")
		assertMatch(t, prompt, `NO memory of it`)
		assertContains(t, prompt, "boom")
	})
}

func TestReviewPromptCarriesTheDiffInline(t *testing.T) {
	task := plan.Task{ID: "T1", Title: "t", Details: "d", Deps: []string{}, Files: []string{}, Acceptance: []string{}}

	t.Run("includes the patch and the file list, and says tool failures are not findings", func(t *testing.T) {
		prompt := ReviewPrompt(task, []string{}, "", []TaskRef{}, &Diff{
			Files:     []string{"a.ts"},
			Patch:     "diff --git a/a.ts b/a.ts\n+const x = 1;\n",
			Truncated: false,
		})
		assertContains(t, prompt, "+const x = 1;")
		assertContains(t, prompt, "a.ts")
		assertMatch(t, prompt, `complete diff`)
		assertMatch(t, prompt, `failure\s+of YOUR tools is never a finding`)
	})

	t.Run("says so when the diff was truncated", func(t *testing.T) {
		prompt := ReviewPrompt(task, []string{}, "", []TaskRef{}, &Diff{Files: []string{}, Patch: "x", Truncated: true})
		assertMatch(t, prompt, `TRUNCATED`)
	})

	t.Run("is unchanged without a diff", func(t *testing.T) {
		assertNoMatch(t, ReviewPrompt(task, []string{}, "", nil, nil), `The change under review`)
	})
}

// From tests/review.test.ts: the schema lives in this package. The
// RawMessage is decoded to check it.
func TestReviewOutputSchema(t *testing.T) {
	var schema struct {
		Properties struct {
			Findings struct {
				Items struct {
					Required   []string                  `json:"required"`
					Properties map[string]map[string]any `json:"properties"`
				} `json:"items"`
			} `json:"findings"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(ReviewOutputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	item := schema.Properties.Findings.Items
	props := item.Properties

	t.Run("lists every property as required, which strict mode demands", func(t *testing.T) {
		required := slices.Sorted(slices.Values(item.Required))
		var keys []string
		for k := range props {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !reflect.DeepEqual(required, keys) {
			t.Errorf("required %v, properties %v", required, keys)
		}
	})

	t.Run("expresses optionality as a nullable type instead", func(t *testing.T) {
		if got, want := props["file"]["type"], []any{"string", "null"}; !reflect.DeepEqual(got, want) {
			t.Errorf("file.type = %v, want %v", got, want)
		}
		if got, want := props["line"]["type"], []any{"integer", "null"}; !reflect.DeepEqual(got, want) {
			t.Errorf("line.type = %v, want %v", got, want)
		}
		if got := props["summary"]["type"]; got != "string" {
			t.Errorf("summary.type = %v, want string", got)
		}
	})

	// The two accepted values are named in the prompt, not constrained here.
	t.Run("asks for the claim as a plain nullable string, like every other optional field", func(t *testing.T) {
		if got, want := props["claim"]["type"], []any{"string", "null"}; !reflect.DeepEqual(got, want) {
			t.Errorf("claim.type = %v, want %v", got, want)
		}
		if _, ok := props["claim"]["enum"]; ok {
			t.Errorf("claim has an enum: %v", props["claim"])
		}
	})
}

// HANDOFF H3c (ADR 0315): in a parallel run the builder runs only the tests
// of what it changed and leaves the full suite to Kalfa's gates; with
// parallel 1 the builder prompt is unchanged.
func TestParallelTesting(t *testing.T) {
	const instruction = "Run only the tests of what you changed"

	t.Run("a parallel 2 builder prompt carries the targeted-tests instruction", func(t *testing.T) {
		for _, prompt := range []string{
			WithParallelTesting(TaskPrompt(testTask, []string{"go test ./..."}, nil, ""), 2),
			WithParallelTesting(RetryPrompt(testTask, 2, []types.Feedback{gate("test", "FAIL")}, nil, nil, ""), 2),
		} {
			assertContains(t, prompt, "## Running tests in a parallel run")
			assertContains(t, prompt, instruction)
			assertContains(t, prompt, "Do not run the full test suite")
			assertContains(t, prompt, "do not start test\nruns in the background")
			assertContains(t, prompt, "Kalfa runs the full verification commands after you")
		}
	})

	t.Run("a parallel 1 builder prompt is unchanged", func(t *testing.T) {
		base := TaskPrompt(testTask, []string{"go test ./..."}, nil, "")
		for _, parallel := range []int{0, 1} {
			if got := WithParallelTesting(base, parallel); got != base {
				t.Fatalf("parallel %d changed the prompt:\n%s", parallel, got)
			}
			if ParallelTestingSection(parallel) != "" {
				t.Fatalf("parallel %d has a section", parallel)
			}
		}
		if strings.Contains(base, instruction) {
			t.Fatalf("the plain task prompt carries the instruction:\n%s", base)
		}
	})
}
