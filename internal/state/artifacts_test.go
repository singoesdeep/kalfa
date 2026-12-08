package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ports describe('ArtifactStore') in tests/observability.test.ts.
func TestArtifactStore(t *testing.T) {
	read := func(t *testing.T, dir, rel string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	newStore := func(t *testing.T, dir, runID string, r *Redactor) *ArtifactStore {
		t.Helper()
		store, err := NewArtifactStore(dir, runID, r, "")
		if err != nil {
			t.Fatal(err)
		}
		return store
	}

	t.Run("writes an attempt artifact at a path the run can cite", func(t *testing.T) {
		dir := t.TempDir()
		store := newStore(t, dir, "20260816-155225", nil)
		ref, err := store.Write("T5", 2, "decision.json", `{"ok":true}`)
		if err != nil {
			t.Fatal(err)
		}
		if ref.Path != ".kalfa/runs/20260816-155225/artifacts/T5/2/decision.json" {
			t.Fatalf("path = %q", ref.Path)
		}
		if got := read(t, dir, ref.Path); got != `{"ok":true}` {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("nests gate output under the gate name", func(t *testing.T) {
		dir := t.TempDir()
		store := newStore(t, dir, "r1", nil)
		ref, err := store.Write("T1", 1, "gates/project-check.stdout.log", "all good\n")
		if err != nil {
			t.Fatal(err)
		}
		if ref.Path != ".kalfa/runs/r1/artifacts/T1/1/gates/project-check.stdout.log" {
			t.Fatalf("path = %q", ref.Path)
		}
	})

	t.Run("streams a sink to disk as chunks arrive, so a crash still leaves a transcript", func(t *testing.T) {
		dir := t.TempDir()
		store := newStore(t, dir, "r1", nil)
		sink, err := store.Sink("T1", 1, "builder.stdout.log")
		if err != nil {
			t.Fatal(err)
		}
		sink.Write("first\n")
		sink.Write("second\n")
		ref := sink.Close()
		if got := read(t, dir, ref.Path); got != "first\nsecond\n" {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("redacts on the way to disk and says that it did", func(t *testing.T) {
		dir := t.TempDir()
		store := newStore(t, dir, "r1", NewRedactor(nil, []string{"NPM_TOKEN=abcdefgh12345678"}))
		ref, err := store.Write("T1", 1, "builder.stdout.log", "using abcdefgh12345678 to publish")
		if err != nil {
			t.Fatal(err)
		}
		if !ref.Redacted {
			t.Fatal("redacted = false")
		}
		if got := read(t, dir, ref.Path); strings.Contains(got, "abcdefgh12345678") {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("cannot be walked out of the run directory by a hostile task id", func(t *testing.T) {
		dir := t.TempDir()
		store := newStore(t, dir, "r1", nil)
		ref, err := store.Write("../../escape", 1, "x.txt", "contained")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(ref.Path, ".kalfa/runs/r1/artifacts/") {
			t.Fatalf("path = %q", ref.Path)
		}
		if strings.Contains(ref.Path, "..") {
			t.Fatalf("path = %q", ref.Path)
		}
	})
}

func TestSafe(t *testing.T) {
	cases := map[string]string{
		"T1":           "T1",
		"../../x":      "____x",
		"":             "_",
		"..":           "_",
		"a b/c":        "a_b_c",
		"gate.name-1_": "gate.name-1_",
		"\U0001F600":   "__",
		"é":            "_",
	}
	for in, want := range cases {
		if got := Safe(in); got != want {
			t.Errorf("Safe(%q) = %q, want %q", in, got, want)
		}
	}
}
