package board

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
)

var boardParityDir = filepath.Join("..", "..", "testdata", "parity", "board")

// TestBoardParity follows boardCases in scripts/parity.mjs for every
// testdata/parity/board/<case>/: plan.json through PlanSchema.parse and
// state.json through readStateFile, then renderBoard, renderBoardPlain and
// renderBoardPlain with interrupted, compared byte for byte.
func TestBoardParity(t *testing.T) {
	entries, err := os.ReadDir(boardParityDir)
	if err != nil {
		t.Fatal(err)
	}
	var cases []string
	for _, e := range entries {
		if e.IsDir() {
			cases = append(cases, e.Name())
		}
	}
	sort.Strings(cases)
	if len(cases) != 5 {
		t.Fatalf("found %d board cases, want 5: %v", len(cases), cases)
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(boardParityDir, name)

			planText, err := os.ReadFile(filepath.Join(dir, "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			var raw any
			if err := json.Unmarshal(planText, &raw); err != nil {
				t.Fatal(err)
			}
			p, issues := plan.ParsePlan(raw)
			if len(issues) > 0 {
				t.Fatalf("ParsePlan: %v", issues)
			}

			loaded, err := state.ReadStateFile(filepath.Join(dir, "state.json"))
			if err != nil || loaded == nil {
				t.Fatalf("ReadStateFile = %v, %v", loaded, err)
			}
			run := &loaded.Record

			goldenText, err := os.ReadFile(filepath.Join(dir, "expected.json"))
			if err != nil {
				t.Fatal(err)
			}
			var golden struct {
				Board            *string `json:"board"`
				Plain            *string `json:"plain"`
				PlainInterrupted *string `json:"plainInterrupted"`
			}
			if err := json.Unmarshal(goldenText, &golden); err != nil {
				t.Fatal(err)
			}
			if golden.Board == nil || golden.Plain == nil || golden.PlainInterrupted == nil {
				t.Fatalf("expected.json lacks board, plain or plainInterrupted")
			}

			check := func(what, got, want string) {
				t.Helper()
				if got != want {
					t.Errorf("%s differs:\n--- got ---\n%s\n--- want ---\n%s", what, got, want)
				}
			}
			check("board", RenderBoard(p, run), *golden.Board)
			check("plain", RenderBoardPlain(p, run, PlainOptions{}), *golden.Plain)
			check("plainInterrupted", RenderBoardPlain(p, run, PlainOptions{Interrupted: true}), *golden.PlainInterrupted)
		})
	}
}
