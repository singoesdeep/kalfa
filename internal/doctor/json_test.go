package doctor

import (
	"encoding/json"
	"testing"
)

// Check's JSON keeps the TypeScript key order, an absent `lines` apart from
// `lines: []`, and leaves HTML escaping to the caller.
func TestCheckJSON(t *testing.T) {
	cases := []struct {
		check Check
		want  string
	}{
		{Check{ID: "a", Label: "b", Status: StatusOK, Detail: "x && <y>"}, `{"id":"a","label":"b","status":"ok","detail":"x && <y>"}`},
		{Check{ID: "a", Label: "b", Status: StatusFail, Detail: "", Lines: []string{}, Remedy: "r"}, `{"id":"a","label":"b","status":"fail","detail":"","lines":[],"remedy":"r"}`},
	}
	for _, c := range cases {
		got, err := c.check.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
		var back Check
		if err := json.Unmarshal(got, &back); err != nil {
			t.Fatal(err)
		}
		if (back.Lines == nil) != (c.check.Lines == nil) || back.Remedy != c.check.Remedy || back.Detail != c.check.Detail {
			t.Errorf("round trip of %s gave %+v", got, back)
		}
	}
}
