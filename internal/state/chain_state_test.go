package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
)

// Tests for chain_state.go (src/auto/state.ts). The TypeScript has no unit
// test of its own for this module; it is exercised through the engine in
// tests/auto.test.ts, whose engine-level cases are ported with G4. These
// tests pin the file format, the read checks and the sort.

// chainGolden is a chain as src/auto/index.ts writes it: the chain literal's
// key order (baseCommit before baseBranch), nextRound's (parentRunId after
// worktree), followupBase and followupCommit, lastStop added later, and keys
// this build does not know at the root, in a round and in a residual entry.
const chainGolden = `{
  "chainId": "20261208-120000",
  "startedAt": "2026-12-08T12:00:00.000Z",
  "settings": {
    "fix_severity": "major",
    "max_rounds": 3,
    "stall_rounds": 2,
    "max_cost_usd": null
  },
  "maxFindingsPerTask": 5,
  "branchTemplate": "kalfa/{run_id}",
  "baseCommit": "0123456789abcdef0123456789abcdef01234567",
  "baseBranch": "main",
  "planPath": "kalfa.plan.json",
  "plan": {
    "version": 1,
    "goal": "Ship it",
    "tasks": [
      {
        "id": "T1",
        "title": "First",
        "details": "Do it <now> & then",
        "deps": [],
        "files": [
          "a.go"
        ],
        "acceptance": [
          "it works"
        ]
      }
    ]
  },
  "runs": [
    {
      "runId": "20261208-120000",
      "branch": "kalfa/20261208-120000",
      "startPoint": "0123456789abcdef0123456789abcdef01234567",
      "worktree": "/work/20261208-120000",
      "status": "finished",
      "costUsd": 1.25,
      "done": 1,
      "blocked": [
        {
          "taskId": "T2",
          "reason": "gates failed",
          "parked": "kalfa/blocked/T2"
        }
      ],
      "protected": [
        {
          "taskId": "T3",
          "paths": [
            "go.mod"
          ]
        }
      ],
      "raised": 2,
      "fixed": 0,
      "rejected": 1,
      "open": {
        "blocker": 0,
        "major": 1,
        "minor": 0
      },
      "openAtThreshold": 1,
      "openIds": [
        "20261208-120000:T1:1"
      ],
      "followupBase": "aaaa",
      "followupCommit": "bbbb",
      "futureRoundKey": {
        "x": [
          1,
          2.5
        ]
      }
    },
    {
      "runId": "20261208-120105",
      "branch": "kalfa/20261208-120105",
      "startPoint": "bbbb",
      "worktree": "/work/20261208-120105",
      "parentRunId": "20261208-120000",
      "status": "running",
      "costUsd": 0,
      "done": 0,
      "blocked": [],
      "protected": [],
      "raised": 0,
      "fixed": 0,
      "rejected": 0,
      "open": {
        "blocker": 0,
        "major": 0,
        "minor": 0
      },
      "openAtThreshold": 0,
      "openIds": []
    }
  ],
  "residual": [
    {
      "id": "20261208-120000:T1:1",
      "round": 1,
      "runId": "20261208-120000",
      "task": "T1",
      "attempt": 2,
      "severity": "major",
      "file": "a.go",
      "line": 10,
      "message": "it breaks",
      "status": "open",
      "note": "kept"
    }
  ],
  "phase": "run",
  "lastStop": "interrupted",
  "futureChainKey": true
}
`

func writeChainFile(t *testing.T, cwd, name, text string) string {
	t.Helper()
	dir := AutoDir(cwd)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestChainStateRoundTrip(t *testing.T) {
	t.Run("a chain written by the TypeScript re-saves byte-identically, unknown keys included", func(t *testing.T) {
		cwd := t.TempDir()
		path := writeChainFile(t, cwd, "20261208-120000.json", chainGolden)
		chains, err := ReadChains(cwd, StateDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(chains) != 1 {
			t.Fatalf("ReadChains found %d chains, want 1", len(chains))
		}
		chain := chains[0]
		if got := chain.Extra.Keys(); len(got) != 1 || got[0] != "futureChainKey" {
			t.Fatalf("chain Extra keys = %v", got)
		}
		if got := chain.Runs[0].Extra.Keys(); len(got) != 1 || got[0] != "futureRoundKey" {
			t.Fatalf("round Extra keys = %v", got)
		}
		if chain.Runs[1].ParentRunID == nil || *chain.Runs[1].ParentRunID != "20261208-120000" {
			t.Fatalf("ParentRunID = %v", chain.Runs[1].ParentRunID)
		}
		if chain.Residual[0].Extra == nil || chain.Residual[0].Extra.Len() != 1 {
			t.Fatalf("residual Extra = %v", chain.Residual[0].Extra)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := SaveChain(cwd, chain); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, path); got != chainGolden {
			t.Fatalf("re-saved chain differs:\n%s", got)
		}
	})

	t.Run("a chain built in Go saves, reads back and re-saves byte-identically", func(t *testing.T) {
		cwd := t.TempDir()
		branch := ""
		tenth, fifth := 0.1, 0.2
		chain := ChainState{
			ChainID:        "20261208-130000",
			StartedAt:      "2026-12-08T13:00:00.000Z",
			BranchTemplate: "kalfa/{run_id}",
			BaseCommit:     "abc",
			BaseBranch:     &branch, // given as empty: still written
			PlanPath:       "kalfa.plan.json",
			Runs:           []AutoRound{{RunID: "20261208-130000", Status: "pending", CostUsd: tenth + fifth}},
			Phase:          "run",
		}
		if err := SaveChain(cwd, chain); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(AutoDir(cwd), "20261208-130000.json")
		first := readText(t, path)
		for _, want := range []string{`"baseBranch": ""`, `"residual": []`, `"blocked": []`, `"openIds": []`, `"costUsd": 0.30000000000000004`} {
			if !strings.Contains(first, want) {
				t.Fatalf("saved chain lacks %s:\n%s", want, first)
			}
		}
		if strings.Contains(first, `"plan"`) || strings.Contains(first, `"endReason"`) {
			t.Fatalf("saved chain has an absent optional:\n%s", first)
		}
		if !strings.HasSuffix(first, "}\n") {
			t.Fatalf("saved chain does not end in a newline: %q", first)
		}
		read, err := ReadChainFile(path, "20261208-130000")
		if err != nil {
			t.Fatal(err)
		}
		if err := SaveChain(cwd, read); err != nil {
			t.Fatal(err)
		}
		if second := readText(t, path); second != first {
			t.Fatalf("re-save differs:\n%s\n---\n%s", first, second)
		}
		entries, _ := os.ReadDir(AutoDir(cwd))
		if len(entries) != 1 {
			t.Fatalf("auto dir holds %d entries, want only the chain (no temp files)", len(entries))
		}
	})
}

func TestReadChainFile(t *testing.T) {
	valid := func() map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(chainGolden), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	cases := []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{"its chainId is not the file's id", func(m map[string]any) { m["chainId"] = "20261208-120001" }},
		{"its chainId is missing", func(m map[string]any) { delete(m, "chainId") }},
		{"its startedAt is not a string", func(m map[string]any) { m["startedAt"] = 5 }},
		{"its runs are not an array", func(m map[string]any) { m["runs"] = map[string]any{} }},
		{"it has no runs", func(m map[string]any) { m["runs"] = []any{} }},
		{"its first round's runId differs from the id", func(m map[string]any) {
			m["runs"].([]any)[0].(map[string]any)["runId"] = "20261208-120105"
		}},
		{"a later round's runId is not a run id", func(m map[string]any) {
			m["runs"].([]any)[1].(map[string]any)["runId"] = "round-2"
		}},
		{"a round is null", func(m map[string]any) { m["runs"] = append(m["runs"].([]any), nil) }},
		{"a field has a type the chain cannot hold", func(m map[string]any) {
			m["runs"].([]any)[0].(map[string]any)["costUsd"] = "free"
		}},
		{"a residual finding does not validate", func(m map[string]any) {
			m["residual"].([]any)[0].(map[string]any)["severity"] = "huge"
		}},
	}
	for _, c := range cases {
		t.Run("rejects a chain when "+c.name+", naming the path", func(t *testing.T) {
			cwd := t.TempDir()
			m := valid()
			c.mutate(m)
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			path := writeChainFile(t, cwd, "20261208-120000.json", string(b))
			_, err = ReadChainFile(path, "20261208-120000")
			if err == nil || err.Error() != "invalid autopilot chain state at "+path {
				t.Fatalf("err = %v", err)
			}
			if _, err := ReadChains(cwd, StateDir); err == nil || err.Error() != "invalid autopilot chain state at "+path {
				t.Fatalf("ReadChains err = %v", err)
			}
		})
	}

	t.Run("rejects null, naming the path", func(t *testing.T) {
		path := writeChainFile(t, t.TempDir(), "20261208-120000.json", "null")
		if _, err := ReadChainFile(path, "20261208-120000"); err == nil || err.Error() != "invalid autopilot chain state at "+path {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("returns the decoder's error for a file that is not JSON", func(t *testing.T) {
		path := writeChainFile(t, t.TempDir(), "20261208-120000.json", "{not json")
		_, err := ReadChainFile(path, "20261208-120000")
		if err == nil || strings.Contains(err.Error(), "invalid autopilot chain state") {
			t.Fatalf("err = %v, want a JSON syntax error", err)
		}
		var syntax *json.SyntaxError
		if !errors.As(err, &syntax) {
			t.Fatalf("err = %T %v, want *json.SyntaxError", err, err)
		}
	})
}

func minimalChain(id, startedAt string) string {
	return `{"chainId":"` + id + `","startedAt":"` + startedAt + `","runs":[{"runId":"` + id + `"}],"residual":[],"phase":"run"}`
}

func TestReadChains(t *testing.T) {
	t.Run("a missing directory has no chains", func(t *testing.T) {
		chains, err := ReadChains(t.TempDir(), StateDir)
		if err != nil || len(chains) != 0 {
			t.Fatalf("ReadChains = %v, %v", chains, err)
		}
	})

	// Review finding 20261208-214933 T9: an empty stateDir read <cwd>/auto
	// instead of defaulting to .kalfa, as the sibling readers and the
	// TypeScript's `stateDir = STATE_DIR` do.
	t.Run("an empty state dir is .kalfa", func(t *testing.T) {
		cwd := t.TempDir()
		dir := filepath.Join(cwd, StateDir, "auto")
		if err := os.MkdirAll(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		text := minimalChain("20261208-100000", "2026-12-08T10:00:00.000Z")
		if err := os.WriteFile(filepath.Join(dir, "20261208-100000.json"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		chains, err := ReadChains(cwd, "")
		if err != nil || len(chains) != 1 || chains[0].ChainID != "20261208-100000" {
			t.Fatalf("ReadChains = %v, %v", chains, err)
		}
	})

	t.Run("reads only <run id>.json files, from the given state dir, newest first", func(t *testing.T) {
		cwd := t.TempDir()
		dir := filepath.Join(cwd, "other-state", "auto")
		if err := os.MkdirAll(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"20261208-100000.json": minimalChain("20261208-100000", "2026-12-08T10:00:00.000Z"),
			"20261208-110000.json": minimalChain("20261208-110000", "2026-12-08T11:00:00.000Z"),
			// Same startedAt as the next: the higher chainId comes first.
			"20261208-090000.json":              minimalChain("20261208-090000", "2026-12-08T12:00:00.000Z"),
			"20261208-090001.json":              minimalChain("20261208-090001", "2026-12-08T12:00:00.000Z"),
			"notes.json":                        "not read",
			"20261208-100000.json.bak":          "not read",
			"20261208-100000.json.0a1b2c3d.tmp": "not read",
		}
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		chains, err := ReadChains(cwd, "other-state")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, c := range chains {
			ids = append(ids, c.ChainID)
		}
		want := "20261208-090001 20261208-090000 20261208-110000 20261208-100000"
		if got := strings.Join(ids, " "); got != want {
			t.Fatalf("order = %s, want %s", got, want)
		}
	})
}

func TestNewestChainFirst(t *testing.T) {
	a := ChainState{ChainID: "20261208-100000", StartedAt: "2026-12-08T10:00:00.000Z"}
	b := ChainState{ChainID: "20261208-110000", StartedAt: "2026-12-08T11:00:00.000Z"}
	c := ChainState{ChainID: "20261208-110001", StartedAt: "2026-12-08T11:00:00.000Z"}
	if NewestChainFirst(b, a) >= 0 || NewestChainFirst(a, b) <= 0 {
		t.Fatal("a later startedAt must sort first")
	}
	if NewestChainFirst(c, b) >= 0 || NewestChainFirst(b, c) <= 0 {
		t.Fatal("with equal startedAt, the higher chainId must sort first")
	}
	if NewestChainFirst(a, a) != 0 {
		t.Fatal("a chain compares equal to itself")
	}
}

func TestIsAutoRunId(t *testing.T) {
	for id, want := range map[string]bool{
		"20261208-120000":   true,
		"20261208-12000":    false,
		"2026120-120000":    false,
		"20261208_120000":   false,
		"20261208-120000\n": false,
		"x20261208-120000":  false,
		"２0261208-120000":   false,
	} {
		if got := IsAutoRunId(id); got != want {
			t.Errorf("IsAutoRunId(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestWriteAtomic(t *testing.T) {
	t.Run("writes through a temp file it always removes, making the parent", func(t *testing.T) {
		cwd := t.TempDir()
		path := filepath.Join(cwd, "a", "b", "c.json")
		if err := WriteAtomic(cwd, path, "one"); err != nil {
			t.Fatal(err)
		}
		if err := WriteAtomic(cwd, path, "two"); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, path); got != "two" {
			t.Fatalf("content = %q", got)
		}
		entries, _ := os.ReadDir(filepath.Dir(path))
		if len(entries) != 1 {
			t.Fatalf("dir holds %d entries, want 1", len(entries))
		}
	})

	t.Run("refuses a path outside the tree before making anything", func(t *testing.T) {
		root := t.TempDir()
		cwd := filepath.Join(root, "repo")
		if err := os.Mkdir(cwd, 0o777); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(root, "elsewhere", "x.json")
		err := WriteAtomic(cwd, outside, "x")
		if err == nil || !strings.Contains(err.Error(), "outside the worktree") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Stat(filepath.Dir(outside)); !os.IsNotExist(err) {
			t.Fatalf("parent of the refused path was made: %v", err)
		}
	})
}

// LedgerEntry's JSON codec, which the chain's residual relies on, writes
// RenderLedger's key order.
func TestResidualEntryOrder(t *testing.T) {
	attempt := 1
	entry := plan.LedgerEntry{ID: "r:T1:1", Round: 1, RunID: "r", Task: "T1", Attempt: &attempt, Severity: "minor", Message: "m", Status: plan.FindingStatus("open")}
	b, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"r:T1:1","round":1,"runId":"r","task":"T1","attempt":1,"severity":"minor","message":"m","status":"open"}`
	if string(b) != want {
		t.Fatalf("got %s, want %s", b, want)
	}
}
