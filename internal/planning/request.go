package planning

import (
	"context"
	"errors"
	"strconv"

	"github.com/singoesdeep/kalfa/internal/agents"
)

// RequestResult is what RequestRevision returns: a revision, or why there
// is none. See ADR 0213.
type RequestResult struct {
	// The run stopped on a provider (ProviderPaused), not on the plan.
	Paused bool
	// Paused on this planner's own provider failure: Error names the planner.
	PlannerUnavailable bool
	// Nil when there is no revision.
	Revision *Revision
	// Why no revision, when there is none: the last validation errors. ""
	// when absent.
	Error     string
	Tries     int
	CostUsd   float64
	CostKnown bool
}

// RequestOptions is requestRevision's options. The TypeScript signal is the
// ctx argument of RequestRevision.
type RequestOptions struct {
	Cwd string
	// At most this many tries; 0 means 3.
	MaxTries int
	// Called before each try. errs is nil on the first try, as the
	// TypeScript's undefined, and the previous try's problems after it. An
	// error is what the TypeScript onTry throws: RequestRevision returns it
	// at once, without invoking the planner again.
	OnTry func(attempt int, errs *string) error
}

// RequestRevision is requestRevision: the repair loop from generatePlan,
// pointed at a revision. Validation errors go back verbatim, at most
// MaxTries times, then it gives up. ctx is the TypeScript AbortSignal (ADR
// 0170); nil is no signal. The error is only ever OnTry's, as the
// TypeScript's only throw is onTry's (ADR 0292); every other way the loop
// ends is in the RequestResult.
func RequestRevision(ctx context.Context, planner agents.Invoker, input ReplanInput, opts RequestOptions) (RequestResult, error) {
	maxTries := opts.MaxTries
	if maxTries == 0 {
		maxTries = 3
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// nil is the TypeScript's undefined: "" is a set, empty repair.
	var repair *string
	setRepair := func(s string) { repair = &s }
	costUsd := 0.0
	costKnown := true
	tries := 0

	for attempt := 1; attempt <= maxTries; attempt++ {
		if ctx.Err() != nil {
			return RequestResult{Error: "aborted by user", Tries: tries, CostUsd: costUsd, CostKnown: costKnown}, nil
		}
		if opts.OnTry != nil {
			if err := opts.OnTry(attempt, repair); err != nil {
				return RequestResult{}, err
			}
		}
		tries = attempt

		repairText := ""
		if repair != nil {
			repairText = *repair
		}
		run, err := planner.Invoke(ctx, ReplanPrompt(input, repairText), agents.InvokeOptions{Cwd: opts.Cwd})
		if err != nil {
			var paused *agents.ProviderPaused
			if errors.As(err, &paused) {
				// The wait stopped the run on this planner's own provider
				// failure: say so the way an unwrapped planner would
				// (docs/QUEUE.md Q1, ADR 0151).
				if paused.Failure != nil {
					msg := PlannerUnavailableMessage(paused.Provider, *paused.Failure)
					return RequestResult{Paused: true, PlannerUnavailable: true, Error: msg, Tries: tries, CostUsd: costUsd, CostKnown: costKnown}, nil
				}
				return RequestResult{Paused: true, Error: paused.Message, Tries: tries, CostUsd: costUsd, CostKnown: costKnown}, nil
			}
			return RequestResult{Error: "the planner could not be started: " + err.Error(), Tries: tries, CostUsd: costUsd, CostKnown: costKnown}, nil
		}
		costUsd += run.CostUsd
		if run.CostKnown != nil && !*run.CostKnown {
			costKnown = false
		}

		// A provider failure is not a bad revision: asking again cannot fix it.
		if run.ProviderFailure != nil {
			return RequestResult{Error: PlannerUnavailableMessage(planner.Provider(), *run.ProviderFailure), Tries: tries, CostUsd: costUsd, CostKnown: costKnown}, nil
		}
		if !run.Ok {
			if run.Error != nil {
				setRepair(*run.Error)
			} else {
				setRepair("the planner process failed")
			}
			continue
		}
		json, ok := ExtractJSON(run.Text)
		if !ok {
			setRepair("Your reply contained no parseable JSON object. Reply with JSON only.")
			continue
		}
		revision, errs, valid := ValidateRevision(input, json)
		if valid {
			return RequestResult{Revision: &revision, Tries: tries, CostUsd: costUsd, CostKnown: costKnown}, nil
		}
		setRepair(errs)
	}

	last := "unknown"
	if repair != nil {
		last = *repair
	}
	return RequestResult{
		Error:     "the planner did not produce a valid revision in " + strconv.Itoa(maxTries) + " tries. Last problems:\n" + last,
		Tries:     tries,
		CostUsd:   costUsd,
		CostKnown: costKnown,
	}, nil
}
