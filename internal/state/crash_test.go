package state

import (
	"os"
	"strings"
	"testing"
)

func crashChain(lastStop, endReason string) ChainState {
	chain := ChainState{ChainID: "20261201-000000", Phase: "run", Runs: []AutoRound{{RunID: "20261201-000001", Status: "running"}}}
	if lastStop != "" {
		chain.LastStop = &lastStop
	}
	if endReason != "" {
		reason := EndReason(endReason)
		chain.EndReason = &reason
		if reason != EndProviderUnavailable {
			chain.Phase = "ended"
		}
	}
	return chain
}

func TestChainCondition(t *testing.T) {
	alive := func(pid int) bool { return pid == 4242 }
	opts := HolderOptions{IsAlive: alive}

	t.Run("an unfinished chain with no lock crashed", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		if got := ChainCondition(dir, crashChain("", ""), opts); got != ConditionCrashed {
			t.Fatalf("condition = %q, want crashed", got)
		}
	})
	t.Run("an unfinished chain whose lock pid is dead crashed", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeLockFile(t, dir, "20261201-000001", 999999)
		if got := ChainCondition(dir, crashChain("", ""), opts); got != ConditionCrashed {
			t.Fatalf("condition = %q, want crashed", got)
		}
	})
	t.Run("a live lock naming one of its rounds runs it", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeLockFile(t, dir, "20261201-000001", 4242)
		if got := ChainCondition(dir, crashChain("", ""), opts); got != ConditionRunning {
			t.Fatalf("condition = %q, want running", got)
		}
	})
	t.Run("a live kalfa run lock on another run does not hold it", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeLockFile(t, dir, "20261201-999999", 4242)
		if got := ChainCondition(dir, crashChain("", ""), opts); got != ConditionCrashed {
			t.Fatalf("condition = %q, want crashed", got)
		}
	})
	t.Run("a live kalfa auto lock that names no round yet holds it", func(t *testing.T) {
		dir := lockTestDir(t)
		mustEnsure(t, dir)
		writeFile(t, lockFileIn(dir), `{"pid":4242,"runId":"20261201-999999","startedAt":"x","command":"kalfa auto"}`)
		if got := ChainCondition(dir, crashChain("", ""), opts); got != ConditionRunning {
			t.Fatalf("condition = %q, want running", got)
		}
	})
	t.Run("a recorded stop is a stop, not a crash", func(t *testing.T) {
		dir := lockTestDir(t)
		for _, chain := range []ChainState{crashChain("interrupted", ""), crashChain("provider_unavailable", ""), crashChain("", "provider_unavailable")} {
			if got := ChainCondition(dir, chain, opts); got != ConditionStopped {
				t.Fatalf("condition = %q, want stopped", got)
			}
		}
	})
	t.Run("an ended chain ended", func(t *testing.T) {
		dir := lockTestDir(t)
		if got := ChainCondition(dir, crashChain("", "converged"), opts); got != ConditionEnded {
			t.Fatalf("condition = %q, want ended", got)
		}
	})
}

func TestQueueConditionAndOwner(t *testing.T) {
	queue := QueueState{Version: 1, QueueID: "20261201-000000"}
	t.Run("an unfinished queue with no owner file crashed", func(t *testing.T) {
		dir := lockTestDir(t)
		if got := QueueCondition(dir, queue, HolderOptions{}); got != ConditionCrashed {
			t.Fatalf("condition = %q, want crashed", got)
		}
	})
	t.Run("its claim holds it, a second claim is refused, and release frees it", func(t *testing.T) {
		dir := lockTestDir(t)
		owner, err := ClaimQueue(dir, queue.QueueID, HolderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := QueueCondition(dir, queue, HolderOptions{}); got != ConditionRunning {
			t.Fatalf("condition = %q, want running", got)
		}
		if _, err := ClaimQueue(dir, queue.QueueID, HolderOptions{}); err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("second claim = %v, want already running", err)
		}
		owner.Release()
		owner.Release()
		if _, err := os.Stat(QueueOwnerPath(dir, queue.QueueID)); !os.IsNotExist(err) {
			t.Fatalf("owner file left behind: %v", err)
		}
		if got := QueueCondition(dir, queue, HolderOptions{}); got != ConditionCrashed {
			t.Fatalf("condition = %q, want crashed", got)
		}
	})
	t.Run("an owner file whose pid is dead crashed, and a claim replaces it", func(t *testing.T) {
		dir := lockTestDir(t)
		if _, err := ClaimQueue(dir, queue.QueueID, HolderOptions{}); err != nil {
			t.Fatal(err)
		}
		dead := HolderOptions{IsAlive: always(false)}
		if got := QueueCondition(dir, queue, dead); got != ConditionCrashed {
			t.Fatalf("condition = %q, want crashed", got)
		}
		if _, err := ClaimQueue(dir, queue.QueueID, dead); err != nil {
			t.Fatalf("claim over a dead owner = %v", err)
		}
	})
	t.Run("a stopped or ended queue is not crashed", func(t *testing.T) {
		dir := lockTestDir(t)
		stopped := queue
		stopped.LastStop = &QueueLastStop{Reason: QueueStopInterrupted}
		if got := QueueCondition(dir, stopped, HolderOptions{}); got != ConditionStopped {
			t.Fatalf("condition = %q, want stopped", got)
		}
		ended := queue
		reason := QueueEndNoPending
		ended.EndReason = &reason
		if got := QueueCondition(dir, ended, HolderOptions{}); got != ConditionEnded {
			t.Fatalf("condition = %q, want ended", got)
		}
	})
}

func TestAbandonMarksTheRunRecord(t *testing.T) {
	dir := lockTestDir(t)
	store, err := NewStateStore(dir, "20261201-000001", "kalfa.plan.json", "", StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRunMeta(RunMeta{}); err != nil {
		t.Fatal(err)
	}
	if err := store.Abandon(); err != nil {
		t.Fatal(err)
	}
	record, err := ReadRunRecord(dir, "")
	if err != nil || record == nil {
		t.Fatalf("read = %v, %v", record, err)
	}
	if record.AbandonedAt == nil || *record.AbandonedAt == "" || record.FinishedAt != nil {
		t.Fatalf("record = abandonedAt %v, finishedAt %v", record.AbandonedAt, record.FinishedAt)
	}
}
