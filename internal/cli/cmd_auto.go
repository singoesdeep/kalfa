package cli

import (
	"context"
	"math"
	"regexp"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// newAutoCmd is `kalfa auto` (auto.ts).
func newAutoCmd(env *Env) *command {
	c := newCommand(env, "auto", "Run the plan and follow up on review findings until the chain stops")
	c.option("-c, --config <path>", "config file")
	c.option("-p, --plan <path>", "initial plan file (default: kalfa.plan.json)")
	c.option("--resume", "continue the most recent unfinished chain using its saved plan and limits").
		withConflicts("plan", "maxRounds", "fixSeverity", "maxCost", "maxGoals", "new")
	c.option("--if-needed", "with --resume: resume the latest chain or queue (with --queue, the latest queue) only if it crashed or stopped interrupted or provider_unavailable; otherwise say why and exit 0")
	c.option("--new", "start a new chain even though the last run is unfinished, marking that run abandoned; with --queue, start a new queue and mark the unfinished queue abandoned")
	c.option("--max-rounds <n>", "maximum follow-up rounds after the initial run").withParser(parseRounds)
	c.option("--fix-severity <blocker|major|minor>", "lowest finding severity to follow up").
		withChoices("blocker", "major", "minor")
	c.option("--max-cost <usd>", "whole-chain cost ceiling in USD").withParser(parseCost)
	c.option("--queue", "plan and run each pending goal of kalfa.queue.json, each stacked on the last; --max-cost then caps the whole queue").
		withConflicts("plan")
	c.option("--max-goals <n>", "with --queue: stop after starting this many goals").withParser(parsePositive)
	c.option("-v, --verbose", "print every command, tool call and gate line as it happens")
	c.option("--jsonl", "emit structured events on stdout and send prose to stderr")
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		return autoAction(ctx, env, autoOptionsOf(inv))
	})
	return c
}

var (
	digitsPattern = regexp.MustCompile(`^\d+$`)
	costPattern   = regexp.MustCompile(`(?i)^(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$`)
)

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// parseRounds is auto.ts parseRounds: a non-negative safe integer, as an int.
func parseRounds(value string) (any, error) {
	count := jsstr.Number(value)
	if !digitsPattern.MatchString(value) || count > maxSafeInteger {
		return nil, &invalidArgument{"expected a non-negative integer"}
	}
	return int(count), nil
}

// parsePositive is auto.ts parsePositive: a safe integer of 1 or more, as an int.
func parsePositive(value string) (any, error) {
	count := jsstr.Number(value)
	if !digitsPattern.MatchString(value) || count > maxSafeInteger || count < 1 {
		return nil, &invalidArgument{"expected a positive integer"}
	}
	return int(count), nil
}

// parseCost is auto.ts parseCost: a finite non-negative amount, as a float64.
func parseCost(value string) (any, error) {
	cost := jsstr.Number(value)
	if !costPattern.MatchString(value) || math.IsInf(cost, 0) || math.IsNaN(cost) {
		return nil, &invalidArgument{"expected a finite non-negative USD amount"}
	}
	return cost, nil
}
