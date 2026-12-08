// Package runner ports src/runner: where a run does its work (the worktree
// it runs in, its branch, src/runner/workspace.ts) and the runner itself
// (src/runner/runner.ts).
//
// Error conventions follow internal/git: a TypeScript function that throws
// returns an error; where the TypeScript returns undefined, the Go function
// returns an empty string.
package runner
