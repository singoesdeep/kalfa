package plan

import (
	"encoding/json"
	"strings"
	"testing"
)

// Go port: the exported pieces internal/state's chain and queue state use
// (ADR 0200, ADR 0201).

func TestLedgerEntryJSON(t *testing.T) {
	t.Run("an entry round-trips in RenderLedger's key order, keeping unknown keys", func(t *testing.T) {
		text := `{"id":"r:T1:1","round":2,"runId":"r","task":"T1","severity":"blocker","file":"a.go","line":3,"message":"<m> &","status":"fixed","test":"x_test.go","later":[1]}`
		var e LedgerEntry
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			t.Fatal(err)
		}
		if e.Round != 2 || e.Severity != "blocker" || e.Extra == nil || e.Extra.Len() != 1 {
			t.Fatalf("decoded %+v", e)
		}
		got, err := e.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != text {
			t.Fatalf("got %s, want %s", got, text)
		}
	})

	t.Run("an entry that does not validate is an error naming the issue", func(t *testing.T) {
		var e LedgerEntry
		err := json.Unmarshal([]byte(`{"id":"r:T1:1","round":0,"runId":"r","task":"T1","severity":"blocker","message":"m","status":"open"}`), &e)
		if err == nil || !strings.Contains(err.Error(), "round: Number must be greater than or equal to 1") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestParseGoal(t *testing.T) {
	t.Run("validates one goal under the given path", func(t *testing.T) {
		_, issues := ParseGoal(map[string]any{"id": "G0", "goal": "", "status": "pending"}, []string{"goals", "3"})
		var lines []string
		for _, issue := range issues {
			lines = append(lines, strings.Join(issue.Path, ".")+": "+issue.Message)
		}
		want := "goals.3.id: must be G followed by a number from 1, e.g. G1\ngoals.3.goal: must not be empty"
		if got := strings.Join(lines, "\n"); got != want {
			t.Fatalf("issues:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("a failed goal without a reason passes: that refinement is the queue file's", func(t *testing.T) {
		g, issues := ParseGoal(map[string]any{"id": "G1", "goal": "g", "status": "failed"}, nil)
		if len(issues) != 0 || g.Status != GoalFailed {
			t.Fatalf("ParseGoal = %+v, %v", g, issues)
		}
	})
}
