package auto

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// A chain whose plan needs what no agent can do is refused before it exists,
// and a saved one is refused again on resume.
func TestAutopilotRefusesAPlanNobodyCanCarryOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"),
		`{"version":1,"goal":"an icon","tasks":[{"id":"T7","title":"icon","kind":"asset","criteria":["it reads as a hammer"]}]}`)
	opts := f.options(none, overrides{}, false, nil)
	canDraw := false
	opts.Config.Agents.Reviewer.Provider = "codex"
	opts.CapabilityProbe = func(_ context.Context, binary string, args ...string) (string, error) {
		switch command := binary + " " + strings.Join(args, " "); {
		case strings.HasSuffix(command, "--version"):
			return "1.0.0\n", nil
		case command == "codex features list" && canDraw:
			return "image_generation  stable  true\n", nil
		}
		return "", errors.New("no answer")
	}
	ran := false
	opts.Run = func(context.Context, runner.Options) (runner.RunSummary, error) {
		ran = true
		return runner.RunSummary{}, errors.New("stopped by the test")
	}

	refused := func() {
		t.Helper()
		ran = false
		_, err := RunAutopilot(context.Background(), opts)
		if err == nil || !strings.Contains(err.Error(), "T7 (asset) needs image_gen") || ran {
			t.Fatalf("err = %v, ran = %v", err, ran)
		}
	}
	refused()
	if _, err := os.Stat(state.AutoDir(f.cwd)); err == nil {
		if chains, err := state.ReadChains(f.cwd, state.StateDir); err != nil || len(chains) != 0 {
			t.Fatalf("a chain was saved: %v, %v", chains, err)
		}
	}

	canDraw = true
	if _, err := RunAutopilot(context.Background(), opts); err != nil || !ran {
		t.Fatalf("with image_gen: %v, ran = %v", err, ran)
	}
	canDraw = false
	opts.Resume = true
	refused()
	if f.chain().Ended() {
		t.Error("the refusal ended the chain")
	}
}
