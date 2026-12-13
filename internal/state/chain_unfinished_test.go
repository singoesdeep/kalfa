package state

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestAutoRoundUnfinished(t *testing.T) {
	t.Parallel()
	round := AutoRound{Blocked: []RoundBlocked{{TaskID: "T1"}, {TaskID: "F2.1"}}, Skipped: []string{"F2.2", "T2", "F2.x"}}
	if got := round.Unfinished(2); !slices.Equal(got, []string{"T1", "T2", "F2.x"}) {
		t.Fatalf("Unfinished(2) = %v", got)
	}
	// Round zero has no findings tasks: every id counts.
	if got := round.Unfinished(0); len(got) != 5 {
		t.Fatalf("Unfinished(0) = %v", got)
	}
	chain := ChainState{Runs: []AutoRound{round, {Status: "pending"}}}
	chain.Runs[0].Status = "finished"
	if got := chain.LastRoundUnfinished(); len(got) != 5 {
		t.Fatalf("LastRoundUnfinished = %v", got)
	}
}

func TestAutoRoundWithoutSkippedKeepsItsJSON(t *testing.T) {
	t.Parallel()
	text, err := json.Marshal(AutoRound{RunID: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), "skipped") {
		t.Fatalf("a round with no skipped tasks wrote the key: %s", text)
	}
	var back AutoRound
	if err := json.Unmarshal([]byte(`{"runId":"r","skipped":["T2"]}`), &back); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(back.Skipped, []string{"T2"}) {
		t.Fatalf("round = %+v", back)
	}
}
