package prompts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/types"
)

var parityDir = filepath.Join("..", "..", "testdata", "parity", "prompts")

// parityCase is one entry of testdata/parity/prompts/cases.json. A key the
// case leaves out decodes to its zero value, which the Go functions take as
// the TypeScript's undefined (ADR 0180).
type parityCase struct {
	Name string `json:"name"`
	Fn   string `json:"fn"`
	Args struct {
		Task             plan.Task        `json:"task"`
		GateCommands     []string         `json:"gateCommands"`
		Completed        []TaskRef        `json:"completed"`
		AdrInstructions  string           `json:"adrInstructions"`
		Attempt          int              `json:"attempt"`
		Feedback         []types.Feedback `json:"feedback"`
		Prior            []PriorAttempt   `json:"prior"`
		ProtectedCallout string           `json:"protectedCallout"`
		Upcoming         []TaskRef        `json:"upcoming"`
		Diff             *Diff            `json:"diff"`
	} `json:"args"`
}

func readGolden(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parityDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// compareText fails with the first line where got and want differ.
func compareText(t *testing.T, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	g := strings.Split(got, "\n")
	w := strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		} else {
			gl = "<end of output>"
		}
		if i < len(w) {
			wl = w[i]
		} else {
			wl = "<end of golden>"
		}
		if gl != wl {
			t.Fatalf("line %d differs:\n got: %q\nwant: %q", i+1, gl, wl)
		}
	}
	t.Fatalf("output differs from the golden only in a way line splitting hides")
}

func TestPromptParity(t *testing.T) {
	var cases []parityCase
	if err := json.Unmarshal([]byte(readGolden(t, "cases.json")), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 8 {
		t.Fatalf("cases.json has %d cases, want at least 8", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			a := c.Args
			var got string
			switch c.Fn {
			case "task":
				got = TaskPrompt(a.Task, a.GateCommands, a.Completed, a.AdrInstructions)
			case "retry":
				got = RetryPrompt(a.Task, a.Attempt, a.Feedback, a.Prior, a.GateCommands, a.AdrInstructions)
			case "review":
				got = ReviewPrompt(a.Task, a.GateCommands, a.ProtectedCallout, a.Upcoming, a.Diff)
			default:
				t.Fatalf("unknown fn %q", c.Fn)
			}
			compareText(t, got, readGolden(t, c.Name+".expected.txt"))
		})
	}

	t.Run("autonomy-contract", func(t *testing.T) {
		compareText(t, AutonomyContract, readGolden(t, "autonomy-contract.expected.txt"))
	})

	t.Run("review-output-schema", func(t *testing.T) {
		compareText(t, string(ReviewOutputSchema), readGolden(t, "review-output-schema.expected.json"))
	})
}
