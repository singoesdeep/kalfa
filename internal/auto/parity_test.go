package auto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
)

// testdata/parity/auto: writeReport over chain.json, once for each case of
// cases.json, compared with report-<reason>.md byte for byte.
func TestWriteReportParity(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "parity", "auto")
	data, err := os.ReadFile(filepath.Join(root, "chain.json"))
	if err != nil {
		t.Fatal(err)
	}
	var chain state.ChainState
	if err := json.Unmarshal(data, &chain); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(root, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Reason      state.EndReason `json:"reason"`
		Rounds      int             `json:"rounds"`
		CostUsd     float64         `json:"costUsd"`
		FinalBranch *string         `json:"finalBranch"`
		Detail      *string         `json:"detail"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	want := map[state.EndReason]bool{
		state.EndInterrupted: true, state.EndProviderUnavailable: true, state.EndRunStopped: true,
		state.EndConverged: true, state.EndMaxRounds: true, state.EndStalled: true,
		state.EndCost: true, state.EndFollowupFailed: true,
	}
	missingBranch := false
	for _, c := range cases {
		if !want[c.Reason] {
			t.Fatalf("cases.json: unexpected or duplicate reason %q", c.Reason)
		}
		delete(want, c.Reason)
		if c.FinalBranch == nil {
			missingBranch = true
		}
		t.Run(string(c.Reason), func(t *testing.T) {
			expected, err := os.ReadFile(filepath.Join(root, "report-"+string(c.Reason)+".md"))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			reportPath := filepath.Join(state.AutoDir(dir), chain.ChainID, "REPORT.md")
			summary := AutoSummary{
				ChainID: chain.ChainID, Reason: c.Reason, Rounds: c.Rounds, CostUsd: c.CostUsd,
				FinalBranch: c.FinalBranch, ReportPath: reportPath, Detail: c.Detail,
			}
			if err := WriteReport(dir, chain, summary); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(reportPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(expected) {
				t.Errorf("REPORT.md differs\n--- got\n%s\n--- want\n%s", got, expected)
			}
		})
	}
	if len(want) != 0 {
		t.Errorf("cases.json misses reasons %v", want)
	}
	if !missingBranch {
		t.Error("cases.json has no case without a finalBranch")
	}
}
