package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// `kalfa stop` through cli.Run, only where nothing can be killed: a temp git
// repository with a .kalfa/ but no run lock.
func TestStopCommand(t *testing.T) {
	t.Run("with no run lock, prints the TypeScript message and exits 0", func(t *testing.T) {
		dir := t.TempDir()
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		if err := os.MkdirAll(filepath.Join(dir, ".kalfa"), 0o755); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		code := Run(context.Background(), []string{"stop"}, Env{Cwd: dir, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
		if want := "nothing is running: no run lock in this repository\n"; out.String() != want || errOut.String() != "" || code != 0 {
			t.Errorf("got %q %q %d, want %q, no stderr and 0", out.String(), errOut.String(), code, want)
		}
		if _, err := os.Stat(filepath.Join(dir, ".kalfa", "journal.jsonl")); err == nil {
			t.Error("a stop with nothing running wrote a journal")
		}
	})
}
