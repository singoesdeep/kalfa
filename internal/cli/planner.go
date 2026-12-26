package cli

import (
	"context"
	"errors"
	"math"
	"os"
	"sync"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/planning"
)

// newPlannerInvoker is `new AgentInvoker(agent, pricing)` for `kalfa plan`
// and `kalfa spec`. Tests replace it to see the agent the command built and
// to answer for it; nothing else assigns it (ADR 0261).
var newPlannerInvoker = func(agent config.Agent, pricing map[string]config.Price) agents.Invoker {
	return agents.NewAgentInvoker(agent, pricing)
}

// plannerConfigFor is the repository's kalfa.yaml, nil when there is none.
func plannerConfigFor(cwd string) (*config.Config, error) {
	if !pathExists(config.FindConfigPath(cwd, "")) {
		return nil, nil
	}
	cfg, _, err := config.LoadConfig(cwd, "")
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

// plannerInvoker is plannerInvoker (program.ts): `agents.planner` when the
// repository's kalfa.yaml sets it, the default read-only claude planner when
// there is no kalfa.yaml. A kalfa.yaml that is there but does not load fails
// the command rather than quietly planning with an agent nobody chose.
// model nil is an omitted --model flag. The config is returned as well, nil
// when there is no kalfa.yaml.
func plannerInvoker(env *Env, cwd string, model *string) (agents.Invoker, *config.Config, error) {
	cfg, err := plannerConfigFor(cwd)
	if err != nil {
		var configErr *config.ConfigError
		if errors.As(err, &configErr) {
			return nil, nil, fail(env, configErr.Message)
		}
		return nil, nil, err
	}
	var pricing map[string]config.Price
	if cfg != nil {
		pricing = cfg.Pricing
	}
	return newPlannerInvoker(planning.ConfiguredPlannerAgent(cfg, model), pricing), cfg, nil
}

// pathExists is existsSync.
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// usd is `$${n.toFixed(4)}`.
func usd(n float64) string { return "$" + jsstr.ToFixed(n, 4) }

// questionCount is Number(opts.questions) || 6.
func questionCount(text string) int {
	n := jsstr.Number(text)
	switch {
	case n != n || n == 0:
		return 6
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < -math.MaxInt32:
		return -math.MaxInt32
	}
	return int(n)
}

// cancelOnInterrupt is `process.once('SIGINT', () => controller.abort())`:
// the first relayed signal cancels the returned context, and relaying stops
// there, so a second one is the process's default. stop releases the relay.
func cancelOnInterrupt(ctx context.Context, env *Env) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	signals := make(chan os.Signal, 1)
	var once sync.Once
	relay := env.NotifySignals(signals)
	stopSignals := func() { once.Do(relay) }
	done := make(chan struct{})
	go func() {
		select {
		case <-signals:
			stopSignals()
			cancel()
		case <-done:
		}
	}()
	return ctx, func() {
		close(done)
		stopSignals()
		cancel()
	}
}
