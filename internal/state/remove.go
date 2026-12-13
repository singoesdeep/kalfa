package state

import (
	"errors"
	"io/fs"
	"time"
)

// removeWaitLimit bounds how long removeRetrying retries a remove that a
// concurrent reader blocks. Readers hold a lock file for a single read.
const removeWaitLimit = 2 * time.Second

// removeRetrying removes path with remove, for the lock files other kalfa
// commands read to see who holds them: the run lock, the queue lock and the
// queue's owner file. A file already gone is not an error. On Windows a
// remove fails while another process has the file open to read it; that read
// is brief, so a transient failure is retried for up to removeWaitLimit
// instead of leaving the lock behind.
func removeRetrying(path string, remove func(string) error) error {
	deadline := time.Now().Add(removeWaitLimit)
	for {
		err := remove(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if !transientRemoveError(err) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
