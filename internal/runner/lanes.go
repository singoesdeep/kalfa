package runner

import "path/filepath"

// TasksRootFor is `<root>/<run-id>.tasks`: beside the run worktree, outside
// the repository (src/runner/lanes.ts:111). The Go runner has no parallel
// lanes yet, but runs started by the TypeScript runner leave these
// directories, and gc collects them.
func TasksRootFor(runDir string) string {
	return filepath.Join(filepath.Dir(runDir), filepath.Base(runDir)+".tasks")
}
