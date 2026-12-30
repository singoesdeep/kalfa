package queue

import (
	"context"
	"testing"
)

func TestTheQueueGivesEveryChainItsVersion(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	if _, err := f.queue(context.Background(), func(o *QueueOptions) { o.Version = "1.2.3" }); err != nil {
		t.Fatal(err)
	}
	if len(f.chains) == 0 {
		t.Fatal("no chain ran")
	}
	for i, chain := range f.chains {
		if chain.Version != "1.2.3" {
			t.Errorf("chain %d has version %q", i, chain.Version)
		}
	}
}
