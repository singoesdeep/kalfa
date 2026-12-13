package process

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// LaneEnv is what a gate or an agent started in a run with parallel lanes
// gets added to its environment, so a test runner sizes itself to its share
// of the machine rather than to all of it (HANDOFF H3c, ADR 0312):
//
//   - KALFA_LANES=<parallel>, always;
//   - GOMAXPROCS=<n>, unless Kalfa's own environment sets it;
//   - GOFLAGS=-p=<n>, or appended to Kalfa's GOFLAGS when that has no -p;
//   - VITEST_MAX_WORKERS=<n>, unless Kalfa's own environment sets it;
//
// where n = max(1, logical CPUs / parallel). With parallel 1 or less it is
// nil: a run one task at a time changes nothing.
//
// The entries are meant to be appended to os.Environ(): a later entry for
// the same name wins in exec.Cmd, which is how GOFLAGS is extended.
func LaneEnv(parallel int) []string {
	return LaneEnvFor(parallel, runtime.NumCPU(), os.LookupEnv)
}

// LaneEnvFor is LaneEnv with the CPU count and the environment lookup
// supplied, for tests. lookup is os.LookupEnv in production, which is
// case-insensitive on Windows.
func LaneEnvFor(parallel, cpus int, lookup func(string) (string, bool)) []string {
	if parallel <= 1 {
		return nil
	}
	n := cpus / parallel
	if n < 1 {
		n = 1
	}
	share := strconv.Itoa(n)
	env := []string{"KALFA_LANES=" + strconv.Itoa(parallel)}
	if _, set := lookup("GOMAXPROCS"); !set {
		env = append(env, "GOMAXPROCS="+share)
	}
	if flags, set := lookup("GOFLAGS"); !set || strings.TrimSpace(flags) == "" {
		env = append(env, "GOFLAGS=-p="+share)
	} else if !hasPFlag(flags) {
		env = append(env, "GOFLAGS="+flags+" -p="+share)
	}
	if _, set := lookup("VITEST_MAX_WORKERS"); !set {
		env = append(env, "VITEST_MAX_WORKERS="+share)
	}
	return env
}

// hasPFlag reports whether a GOFLAGS value already sets the build
// parallelism: a -p=<n> or --p=<n> field. GOFLAGS fields are separated by
// spaces and each must be a single -flag=value or -flag.
func hasPFlag(flags string) bool {
	for _, field := range strings.Fields(flags) {
		name := strings.TrimLeft(field, "-")
		if len(name) == len(field) {
			continue
		}
		if name == "p" || strings.HasPrefix(name, "p=") {
			return true
		}
	}
	return false
}
