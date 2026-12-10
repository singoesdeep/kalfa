package agents

import "time"

// scratchRetries and scratchRetryDelay are rmSync's maxRetries and
// retryDelay in removeScratch.
const (
	scratchRetries    = 5
	scratchRetryDelay = 200 * time.Millisecond
)

// RemoveScratch is removeScratch: remove a call's scratch directory. On
// Windows a file the agent just wrote can still be held open for a moment
// (the agent's process tree, an indexer, an antivirus scan), and removal then
// fails. A leftover temp directory must never end the run, so retry briefly
// and then leave it. remove is os.RemoveAll in production; it is tried once
// and then up to scratchRetries more times, scratchRetryDelay apart, and
// every error is swallowed (ADR 0179).
func RemoveScratch(dir string, remove func(string) error) {
	for attempt := 0; ; attempt++ {
		if remove(dir) == nil || attempt == scratchRetries {
			// Left in the OS temp directory on failure; harmless.
			return
		}
		time.Sleep(scratchRetryDelay)
	}
}
