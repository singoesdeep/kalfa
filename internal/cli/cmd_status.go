package cli

import (
	"context"
	"math"
	"os"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// newStatusCmd is `kalfa status` (program.ts). Text that starts with
// 'kalfa: ' goes to stderr, everything else to stdout; under --watch
// everything goes to stdout, as watchRun's default write does.
func newStatusCmd(env *Env) *command {
	c := newCommand(env, "status", "Where the current run got to")
	c.option("-p, --plan <path>", "plan file").withDefault("kalfa.plan.json")
	c.option("--json", "machine-readable output")
	c.option("-w, --watch", "follow the run until it finishes; exits 0 clean, 2 needs you, 3 the run died")
	c.option("--interval <ms>", "how often --watch checks for new events").withDefault("1000")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		planPath, _ := inv.String("plan")
		if inv.Bool("watch") {
			interval, _ := inv.String("interval")
			return statusWatch(ctx, env, planPath, interval, inv.Bool("json"))
		}
		code, err := showStatus(statusOptions{
			Cwd:          env.Cwd,
			PlanPath:     planPath,
			PlanExplicit: inv.Source("plan") == "cli",
			JSON:         inv.Bool("json"),
			Write: func(text string) {
				if strings.HasPrefix(text, "kalfa: ") {
					writeString(env.Stderr, text)
				} else {
					writeString(env.Stdout, text)
				}
			},
		})
		if err != nil {
			return err
		}
		if code != 0 {
			return &ExitError{Code: code}
		}
		return nil
	})
	return c
}

// statusWatch is the --watch branch of `kalfa status`. It costs nothing and
// calls nothing: it reads local files and sleeps.
func statusWatch(ctx context.Context, env *Env, planPath, interval string, asJSON bool) error {
	var p *plan.Plan
	if loaded, _, err := config.LoadPlan(env.Cwd, planPath); err == nil {
		p = &loaded
	}
	// A board needs the plan; transitions do not. Watching without one is
	// better than refusing to watch.

	// process.once('SIGINT', () => controller.abort()): the first interrupt
	// ends the watch, and stopping the relay gives any later one its default
	// effect (ADR 0256).
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	signals := make(chan os.Signal, 1)
	stop := env.NotifySignals(signals)
	defer stop()
	go func() {
		select {
		case <-signals:
			stop()
			cancel()
		case <-ctx.Done():
		}
	}()

	code, err := watchRun(watchOptions{
		Cwd:    env.Cwd,
		Plan:   p,
		JSON:   asJSON,
		TTY:    env.StdoutIsTTY,
		PollMs: watchPollMs(interval),
		Write:  func(text string) { writeString(env.Stdout, text) },
		Ctx:    ctx,
	})
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// watchPollMs is Math.max(100, Number(interval) || 1000), as the delay
// setTimeout uses: a fraction is truncated, and a delay past 2^31-1 is 1.
// TODO(port): Node's overflow to a 1ms poll is kept as is (ADR 0256).
func watchPollMs(interval string) int {
	n := jsstr.Number(interval)
	if math.IsNaN(n) || n == 0 {
		n = 1000
	}
	n = math.Max(100, n)
	if n > math.MaxInt32 {
		return 1
	}
	return int(n)
}
