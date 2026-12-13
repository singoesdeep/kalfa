package queue

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/auto"
	"github.com/singoesdeep/kalfa/internal/state"
)

// A goal whose chain ends with tasks still blocked fails, and the queue
// ends instead of planning the next goal on its incomplete branch
// (ADR 0322).
func TestQueueEndsOnAGoalLeftBlocked(t *testing.T) {
	t.Parallel()

	wantEnded := func(t *testing.T, f *queueFixture) {
		t.Helper()
		final := f.state()
		if final.EndReason == nil || *final.EndReason != state.QueueEndBlocked || final.LastStop != nil {
			t.Fatalf("endReason = %v, lastStop = %+v", final.EndReason, final.LastStop)
		}
		g1 := f.goal("G1")
		if g1.Status != "failed" || deref(g1.EndReason) != "stalled" || !strings.Contains(deref(g1.Reason), "T1") {
			t.Fatalf("G1 = %+v", g1)
		}
		if g2 := f.goal("G2"); g2.Status != "pending" || g2.StartedAt != nil {
			t.Fatalf("G2 = %+v", g2)
		}
		f.mu.Lock()
		_, plannedG2 := f.plannedOn["G2"]
		f.mu.Unlock()
		if plannedG2 {
			t.Fatal("G2 was planned on G1's incomplete branch")
		}
	}

	t.Run("the live chain's end stops the queue", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.failBuilds = true
		result, err := f.queue(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Reason != "blocked" || result.Resumable {
			t.Fatalf("result = %+v", result)
		}
		wantEnded(t, f)
		if chain := f.chainOf("G1"); len(chain.Runs) != 2 || deref((*string)(chain.EndReason)) != "stalled" {
			t.Fatalf("chain = %+v", chain)
		}
	})

	t.Run("a resume that finds the chain ended stops the queue too", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.failBuilds = true
		// The process dies after the chain ended and before the queue settled it.
		crashed, err := f.queue(context.Background(), func(o *QueueOptions) {
			o.RunChain = func(ctx context.Context, opts auto.Options) (auto.AutoSummary, error) {
				if _, err := f.runChain(ctx, opts); err != nil {
					return auto.AutoSummary{}, err
				}
				return auto.AutoSummary{}, errors.New("killed before settling")
			}
		})
		if err == nil {
			t.Fatalf("queue = %+v, want the injected error", crashed)
		}
		if g1 := f.goal("G1"); g1.Status != "running" {
			t.Fatalf("G1 = %+v", g1)
		}
		resumed, err := f.queue(context.Background(), resume)
		if err != nil {
			t.Fatal(err)
		}
		if resumed.Reason != "blocked" {
			t.Fatalf("resumed = %+v", resumed)
		}
		wantEnded(t, f)
	})
}
