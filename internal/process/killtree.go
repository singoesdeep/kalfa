// Package process ends spawned children together with everything they
// started, and spawns shell commands the way Node's spawn(command,
// {shell: true}) does. It ports src/process/kill-tree.ts and the
// process-table helpers of src/runner/stop.ts (ADR 0163).
package process

import (
	"os"
	"time"
)

// StdioDrain is how long to wait for stdio to drain after the child has
// exited (STDIO_DRAIN_MS). Set it as exec.Cmd.WaitDelay.
//
// Waiting for the pipes to close is correct — it means the process is gone
// AND its output is complete — but it may never happen (see KillTree), and
// an unattended runner that waits forever for it is worse than one that
// returns a few bytes short. Long enough for an ordinary flush, short enough
// that a stuck pipe costs seconds instead of the night.
const StdioDrain = 2 * time.Second

// KillTreeOptions are KillTree's options.
type KillTreeOptions struct {
	// Descendants is POSIX only: also SIGKILL every descendant found with
	// ps (the listing `kalfa stop` uses), not just the child. Windows always
	// takes the tree.
	Descendants bool
	// Fallback is Windows only: if taskkill cannot be started or exits
	// nonzero, kill the child itself. Only the shell dies, not the tree, but
	// its exit is what starts the caller's bounded drain; left alive,
	// nothing would ever settle. Gates ask for it; the agent runner keeps
	// the plain fire-and-forget taskkill.
	Fallback bool
	// OnFallbackKill is Windows only, and used only with Fallback. When set,
	// the fallback kill runs through it instead of directly: it must call
	// kill at most once, and kill reports whether the child was killed. Go's
	// Kill leaves the child exit code 1, where Node's child.kill('SIGKILL')
	// settles with a null code, so a caller that reports the code records
	// the kill here, under the same lock it settles under (ADR 0287).
	OnFallbackKill func(kill func() bool)
}

// KillTree kills a child and everything it started. It never reports an
// error: it runs on a timeout path where there is nobody to report to, and
// a failure here must not replace the real outcome.
//
// On Windows a shell command runs through cmd.exe, so the real command is a
// grandchild, and killing the child kills only the shell. The orphan keeps
// the inherited stdout and stderr pipes open, and whatever waits for them
// never returns. `taskkill /T` walks the tree; it is started and not waited
// for.
//
// On POSIX the child itself is SIGKILLed. With Descendants, every
// descendant ps lists is SIGKILLed first, deepest last-found first; the
// listing is taken before anything is killed, because once the shell dies
// its children are reparented and no longer show up under its pid.
func KillTree(p *os.Process, opts KillTreeOptions) {
	if p == nil {
		return
	}
	killTree(p, opts)
}
