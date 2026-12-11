package spec

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadSpec(t *testing.T) {
	t.Run("a missing spec is absent", func(t *testing.T) {
		if text, ok := ReadSpec(t.TempDir()); ok || text != "" {
			t.Fatalf("ReadSpec = %q, %v; want absent", text, ok)
		}
	})

	t.Run("an empty spec is absent", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, " \n\t\n")
		if text, ok := ReadSpec(dir); ok || text != "" {
			t.Fatalf("ReadSpec = %q, %v; want absent", text, ok)
		}
	})

	t.Run("a spec that is a directory is absent", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, SPECPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, ok := ReadSpec(dir); ok {
			t.Fatal("ReadSpec of a directory should be absent")
		}
	})

	t.Run("a spec is read and trimmed", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "\uFEFF\n# Spec\n\n## Non-goals\n- x\n\n")
		text, ok := ReadSpec(dir)
		if !ok || text != "# Spec\n\n## Non-goals\n- x" {
			t.Fatalf("ReadSpec = %q, %v", text, ok)
		}
	})

	t.Run("paths are under docs", func(t *testing.T) {
		if PRDPath != filepath.Join("docs", "PRD.md") || SPECPath != filepath.Join("docs", "SPEC.md") {
			t.Fatalf("paths = %q, %q", PRDPath, SPECPath)
		}
	})
}

func write(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, DocsDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SPECPath), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
