package process

import (
	"reflect"
	"testing"
)

func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

func TestLaneEnvFor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		parallel int
		cpus     int
		env      map[string]string
		want     []string
	}{
		{"one lane changes nothing", 1, 16, nil, nil},
		{"zero is one lane", 0, 16, nil, nil},
		{"an even share", 3, 16, nil, []string{"KALFA_LANES=3", "GOMAXPROCS=5", "GOFLAGS=-p=5", "VITEST_MAX_WORKERS=5"}},
		{"never below one", 4, 2, nil, []string{"KALFA_LANES=4", "GOMAXPROCS=1", "GOFLAGS=-p=1", "VITEST_MAX_WORKERS=1"}},
		{"variables already set are kept", 2, 8, map[string]string{"GOMAXPROCS": "12", "VITEST_MAX_WORKERS": "3", "GOFLAGS": "-p=2"},
			[]string{"KALFA_LANES=2"}},
		{"GOFLAGS without -p is extended", 2, 8, map[string]string{"GOFLAGS": "-mod=mod -pkgdir=/x"},
			[]string{"KALFA_LANES=2", "GOMAXPROCS=4", "GOFLAGS=-mod=mod -pkgdir=/x -p=4", "VITEST_MAX_WORKERS=4"}},
		{"GOFLAGS with --p is kept", 2, 8, map[string]string{"GOFLAGS": "-race --p=1"},
			[]string{"KALFA_LANES=2", "GOMAXPROCS=4", "VITEST_MAX_WORKERS=4"}},
		{"an empty GOFLAGS gets -p", 2, 8, map[string]string{"GOFLAGS": " "},
			[]string{"KALFA_LANES=2", "GOMAXPROCS=4", "GOFLAGS=-p=4", "VITEST_MAX_WORKERS=4"}},
	}
	for _, tc := range cases {
		got := LaneEnvFor(tc.parallel, tc.cpus, lookupIn(tc.env))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
