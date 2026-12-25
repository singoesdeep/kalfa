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

func TestSaveOutput(t *testing.T) {
	const secret = "abcdefgh12345678"
	dir := t.TempDir()
	store, err := NewArtifactStore(dir, "r1", NewRedactor(nil, []string{"NPM_TOKEN=" + secret}), "")
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src")
	save := func(t *testing.T, gate, rel, content string) (ArtifactRef, string) {
		t.Helper()
		writeFile(t, src, content)
		ref, err := store.SaveOutput("T1", 1, "gates", gate, rel, src)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ref.Path)))
		if err != nil {
			t.Fatal(err)
		}
		return ref, string(got)
	}
	const base = ".kalfa/runs/r1/artifacts/T1/1/gates/"

	t.Run("masks text", func(t *testing.T) {
		ref, got := save(t, "shots", "out/log.txt", "é using "+secret+"\r\n")
		if ref.Path != base+"shots/outputs/out/log.txt" || !ref.Redacted {
			t.Fatalf("ref = %+v", ref)
		}
		if got != "é using [redacted:NPM_TOKEN]\r\n" {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("copies anything else byte for byte", func(t *testing.T) {
		for _, content := range []string{"\x89PNG\r\n\xff\xfe " + secret, "nul \x00 " + secret} {
			ref, got := save(t, "shots", "a.png", content)
			if got != content || ref.Redacted {
				t.Fatalf("content = %q, ref = %+v, want %q", got, ref, content)
			}
		}
	})

	t.Run("replaces an existing file", func(t *testing.T) {
		save(t, "shots", "again.txt", "a longer first version")
		if _, got := save(t, "shots", "again.txt", "second"); got != "second" {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("makes the gate name safe and keeps the relative path", func(t *testing.T) {
		one, first := save(t, "web/../my shots", "a b/ü.txt", "one")
		if want := base + "web/_/my_shots/outputs/a b/ü.txt"; one.Path != want {
			t.Fatalf("path = %q, want %q", one.Path, want)
		}
		two, second := save(t, "web/../my shots", "a_b/_.txt", "two")
		if one.Path == two.Path || first != "one" || second != "two" {
			t.Fatalf("%q = %q, %q = %q", one.Path, first, two.Path, second)
		}
	})

	t.Run("refuses a path that is not local", func(t *testing.T) {
		for _, rel := range []string{"../x.png", "a/../../x.png", "/x.png", "", "."} {
			if ref, err := store.SaveOutput("T1", 1, "gates", "shots", rel, src); err == nil {
				t.Errorf("%q was saved at %s", rel, ref.Path)
			}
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
