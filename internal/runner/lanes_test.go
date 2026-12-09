package runner

import (
	"path/filepath"
	"testing"
)

func TestTasksRootFor(t *testing.T) {
	a := t.TempDir()
	if got, want := TasksRootFor(filepath.Join(a, "r1")), filepath.Join(a, "r1.tasks"); got != want {
		t.Fatalf("TasksRootFor = %q, want %q", got, want)
	}
	if got, want := TasksRootFor(filepath.Join(a, "wt", "20261101-000001")), filepath.Join(a, "wt", "20261101-000001.tasks"); got != want {
		t.Fatalf("TasksRootFor = %q, want %q", got, want)
	}
}
