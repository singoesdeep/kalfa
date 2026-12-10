//go:build !linux

package gates

import "testing"

func zombieHarness() int { return 2 }

func subreaper() int { return 2 }

func runZombieCase(t *testing.T) {
	t.Skip("needs Linux: the fixture parks the killed descendant on a PR_SET_CHILD_SUBREAPER process and reads its state from /proc/<pid>/stat")
}
