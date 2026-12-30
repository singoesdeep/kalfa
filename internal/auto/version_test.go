package auto

import (
	"context"
	"errors"
	"testing"

	"github.com/singoesdeep/kalfa/internal/runner"
)

func TestAutopilotGivesTheRunItsVersion(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	opts := f.options(none, overrides{}, false, nil)
	opts.Version = "1.2.3"
	got := ""
	opts.Run = func(_ context.Context, o runner.Options) (runner.RunSummary, error) {
		got = o.Version
		return runner.RunSummary{}, errors.New("stopped by the test")
	}
	_, _ = RunAutopilot(context.Background(), opts)
	if got != "1.2.3" {
		t.Errorf("version = %q", got)
	}
}
