package followup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
)

var followupParityDir = filepath.Join("..", "..", "testdata", "parity", "followup")

// followupCases is testdata/parity/followup/cases.json.
type followupCases struct {
	Plans []struct {
		Name               string             `json:"name"`
		RunID              string             `json:"runId"`
		Round              int                `json:"round"`
		Open               []plan.LedgerEntry `json:"open"`
		Ledger             []plan.LedgerEntry `json:"ledger"`
		MaxFindingsPerTask int                `json:"maxFindingsPerTask"`
	} `json:"plans"`
	Trend []struct {
		Round    int      `json:"round"`
		Findings int      `json:"findings"`
		CostUsd  *float64 `json:"costUsd"`
	} `json:"trend"`
	SourceArea []*string `json:"sourceArea"`
}

func readParity(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(followupParityDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestFollowupParity(t *testing.T) {
	var cases followupCases
	if err := json.Unmarshal([]byte(readParity(t, "cases.json")), &cases); err != nil {
		t.Fatal(err)
	}

	for _, c := range cases.Plans {
		t.Run(c.Name, func(t *testing.T) {
			p, ok, err := BuildFollowupPlan(c.RunID, c.Round, c.Open, c.Ledger, c.MaxFindingsPerTask)
			if err != nil {
				t.Fatal(err)
			}
			want, readErr := os.ReadFile(filepath.Join(followupParityDir, c.Name+".plan.json"))
			if errors.Is(readErr, fs.ErrNotExist) {
				if ok {
					t.Fatalf("BuildFollowupPlan returned a plan where the TypeScript returns undefined")
				}
			} else if readErr != nil {
				t.Fatal(readErr)
			} else {
				if !ok {
					t.Fatalf("BuildFollowupPlan returned no plan")
				}
				raw, err := json.Marshal(p)
				if err != nil {
					t.Fatal(err)
				}
				got, err := jsstr.StringifyIndent(raw, "  ")
				if err != nil {
					t.Fatal(err)
				}
				if got != string(want) {
					t.Errorf("plan:\n%s\nwant:\n%s", got, want)
				}
			}
			if got, want := RenderFindingsDoc(c.RunID, c.Round, c.Open), readParity(t, c.Name+".findings.md"); got != want {
				t.Errorf("findings doc:\n%s\nwant:\n%s", got, want)
			}
		})
	}

	t.Run("trend", func(t *testing.T) {
		trend := make([]RoundTrend, len(cases.Trend))
		for i, r := range cases.Trend {
			trend[i] = RoundTrend{Round: r.Round, Findings: r.Findings, CostUsd: r.CostUsd}
		}
		if got, want := RenderTrend(trend), readParity(t, "trend.txt"); got != want {
			t.Errorf("trend:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("sourceArea", func(t *testing.T) {
		type row struct {
			Input *string `json:"input"`
			Area  string  `json:"area"`
		}
		rows := make([]row, len(cases.SourceArea))
		for i, input := range cases.SourceArea {
			file := ""
			if input != nil {
				file = *input
			}
			rows[i] = row{Input: input, Area: SourceArea(file)}
		}
		raw, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		got, err := jsstr.StringifyIndent(raw, "  ")
		if err != nil {
			t.Fatal(err)
		}
		if want := readParity(t, "sourceArea.json"); got+"\n" != want {
			t.Errorf("sourceArea:\n%s\nwant:\n%s", got, want)
		}
	})
}
