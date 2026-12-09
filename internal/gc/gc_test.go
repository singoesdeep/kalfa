package gc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/state"
)

// tests/gc.test.ts. The cases whose body calls runGc (the CLI) are ported
// in command_test.go, against RunCommand.

func mustPlan(t *testing.T, f *gcFixture, opts Options) GcPlan {
	t.Helper()
	plan, err := PlanGc(f.repo, f.isolation(), opts)
	if err != nil {
		t.Fatalf("PlanGc: %v", err)
	}
	return plan
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v, want %#v", what, got, want)
	}
}

func findPath(paths []GcPath, kind GcPathKind) *GcPath {
	for i := range paths {
		if paths[i].Kind == kind {
			return &paths[i]
		}
	}
	return nil
}

func findResult(results []GcResult, kind GcPathKind) *GcResult {
	for i := range results {
		if results[i].Kind == kind {
			return &results[i]
		}
	}
	return nil
}

func keptWhy(plan GcPlan) map[string]string {
	why := map[string]string{}
	for _, k := range plan.Kept {
		why[k.RunID] = k.Why
	}
	return why
}

func TestKalfaGc(t *testing.T) {
	t.Run("a dry run deletes nothing and reports the candidates and the space they would free", func(t *testing.T) {
		f := newGcFixture(t)
		var paths []string
		for n := 1; n <= 5; n++ {
			paths = append(paths, f.makeRun("20261101-00000"+string(rune('0'+n)), runOpts{finishedAt: day(float64(10 - n)), tasks: []string{"T1"}}))
		}
		before := f.branches()
		plan := mustPlan(t, f, Options{Now: NOW, IsAlive: dead})
		equal(t, "candidates", candidateIDs(plan), []string{"20261101-000001", "20261101-000002"})
		var kinds []string
		for _, p := range plan.Candidates[0].Paths {
			kinds = append(kinds, string(p.Kind))
		}
		sort.Strings(kinds)
		equal(t, "kinds", kinds, []string{"task-worktree", "worktree"})
		for _, c := range plan.Candidates {
			for _, p := range c.Paths {
				if !(p.Bytes > 0 && p.Skip == "") {
					t.Fatalf("path %+v: want bytes > 0 and no skip", p)
				}
			}
		}

		for _, p := range paths {
			if !existsPath(p) || !existsPath(p+".tasks") {
				t.Fatalf("%s or its .tasks is gone", p)
			}
		}
		equal(t, "branches", f.branches(), before)
	})

	t.Run("--keep keeps the newest n finished runs and --older-than limits removal to runs finished before then", func(t *testing.T) {
		f := newGcFixture(t)
		f.makeRun("20261101-000001", runOpts{finishedAt: day(30)})
		f.makeRun("20261101-000002", runOpts{finishedAt: day(20)})
		f.makeRun("20261101-000003", runOpts{finishedAt: day(5)})
		f.makeRun("20261101-000004", runOpts{finishedAt: day(2)})
		f.makeRun("20261101-000005", runOpts{finishedAt: day(1)})
		f.makeRun("20261101-000006", runOpts{}) // unfinished

		equal(t, "default", candidateIDs(mustPlan(t, f, Options{Now: NOW, IsAlive: dead})), []string{"20261101-000001", "20261101-000002"})
		equal(t, "keep 1", candidateIDs(mustPlan(t, f, Options{Keep: intp(1), Now: NOW, IsAlive: dead})), []string{
			"20261101-000001", "20261101-000002", "20261101-000003", "20261101-000004",
		})
		equal(t, "keep 0", candidateIDs(mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})), []string{
			"20261101-000001", "20261101-000002", "20261101-000003", "20261101-000004", "20261101-000005",
		})
		equal(t, "older than 10", candidateIDs(mustPlan(t, f, Options{Keep: intp(0), OlderThanDays: f64p(10), Now: NOW, IsAlive: dead})), []string{
			"20261101-000001", "20261101-000002",
		})
		equal(t, "older than 25", candidateIDs(mustPlan(t, f, Options{Keep: intp(0), OlderThanDays: f64p(25), Now: NOW, IsAlive: dead})), []string{
			"20261101-000001",
		})
		plan := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		found := false
		for _, k := range plan.Kept {
			if k == (GcKept{RunID: "20261101-000006", Why: "not finished"}) {
				found = true
			}
		}
		if !found {
			t.Fatalf("kept = %+v, want the unfinished run", plan.Kept)
		}
	})

	t.Run("never touches the current run, a live-locked run, a run in an unfinished chain, or a protected run", func(t *testing.T) {
		f := newGcFixture(t)
		current := f.makeRun("20261101-000001", runOpts{finishedAt: day(9), current: true, tasks: []string{"T1"}})
		locked := f.makeRun("20261101-000002", runOpts{finishedAt: day(8), tasks: []string{"T1"}})
		chained := f.makeRun("20261101-000003", runOpts{finishedAt: day(7), tasks: []string{"T1"}})
		chainedRoot := f.makeRun("20261101-000004", runOpts{finishedAt: day(6)})
		protectedRun := f.makeRun("20261101-000005", runOpts{finishedAt: day(5)})
		endedChain := f.makeRun("20261101-000006", runOpts{finishedAt: day(4)})
		free := f.makeRun("20261101-000007", runOpts{finishedAt: day(3)})

		writeJSON(t, filepath.Join(f.repo, ".kalfa", "run.lock"),
			map[string]any{"pid": 424242, "runId": "20261101-000002", "startedAt": day(8), "command": "kalfa run"})
		chain := func(id string, runs []string, endReason string) {
			rounds := []any{}
			for _, runID := range runs {
				rounds = append(rounds, map[string]any{"runId": runID})
			}
			doc := map[string]any{"chainId": id, "startedAt": day(9), "runs": rounds}
			if endReason != "" {
				doc["endReason"] = endReason
			}
			writeJSON(t, filepath.Join(f.repo, ".kalfa", "auto", id+".json"), doc)
		}
		chain("20261101-000004", []string{"20261101-000004", "20261101-000003"}, "")
		chain("20261101-000006", []string{"20261101-000006"}, "converged")

		before := f.branches()
		plan := mustPlan(t, f, Options{
			Keep:            intp(0),
			Now:             NOW,
			IsAlive:         func(pid int) bool { return pid == 424242 },
			ProtectedRunIDs: map[string]bool{"20261101-000005": true},
		})
		equal(t, "candidates", candidateIDs(plan), []string{"20261101-000006", "20261101-000007"})
		why := keptWhy(plan)
		equal(t, "why 1", why["20261101-000001"], "current run")
		equal(t, "why 2", why["20261101-000002"], "held by a live lock")
		equal(t, "why 3", why["20261101-000003"], "in unfinished chain 20261101-000004")
		equal(t, "why 4", why["20261101-000004"], "in unfinished chain 20261101-000004")
		equal(t, "why 5", why["20261101-000005"], "protected")

		results := ApplyGc(plan)
		for _, r := range results {
			if r.Result != "removed" {
				t.Fatalf("result %+v, want removed", r)
			}
		}
		for _, p := range []string{current, locked, chained, chainedRoot, protectedRun} {
			if !existsPath(p) {
				t.Fatalf("%s was removed", p)
			}
		}
		for _, p := range []string{current, locked, chained} {
			if !existsPath(filepath.Join(p+".tasks", "T1")) {
				t.Fatalf("%s.tasks/T1 was removed", p)
			}
		}
		if existsPath(endedChain) || existsPath(free) {
			t.Fatal("a candidate stayed")
		}

		// A lock whose process is dead protects nothing.
		stale := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		found := false
		for _, id := range candidateIDs(stale) {
			found = found || id == "20261101-000002"
		}
		if !found {
			t.Fatalf("candidates = %v, want the stale-locked run", candidateIDs(stale))
		}
		equal(t, "branches", f.branches(), before)
	})

	t.Run("skips and lists a dirty run worktree, and removes a dirty task worktree of a finished run", func(t *testing.T) {
		f := newGcFixture(t)
		run := f.makeRun("20261101-000001", runOpts{finishedAt: day(9), tasks: []string{"T1"}})
		task := filepath.Join(run+".tasks", "T1")
		writeFile(t, filepath.Join(run, "wip.txt"), "unsaved\n")
		writeFile(t, filepath.Join(task, "seed.txt"), "changed\n")
		writeFile(t, filepath.Join(task, "scratch.txt"), "scratch\n")
		before := f.branches()

		plan := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		paths := plan.Candidates[0].Paths
		equal(t, "worktree skip", findPath(paths, KindWorktree).Skip, UNCOMMITTED)
		equal(t, "task skip", findPath(paths, KindTaskWorktree).Skip, "")

		results := ApplyGc(plan)
		equal(t, "worktree result", findResult(results, KindWorktree).Result, "skipped: "+UNCOMMITTED)
		equal(t, "task result", findResult(results, KindTaskWorktree).Result, "removed")
		if !existsPath(filepath.Join(run, "wip.txt")) {
			t.Fatal("wip.txt is gone")
		}
		if existsPath(task) || existsPath(run+".tasks") {
			t.Fatal("the task worktree or its .tasks directory stayed")
		}
		if strings.Contains(gitIn(t, f.repo, "worktree", "list", "--porcelain"), ".tasks/T1") {
			t.Fatal("git still lists the task worktree")
		}
		equal(t, "branches", f.branches(), before)
		if !strings.Contains(f.branches(), "kalfa/20261101-000001--T1") {
			t.Fatal("the task branch is gone")
		}
	})

	t.Run("--artifacts removes the artifacts directory and keeps state.json", func(t *testing.T) {
		f := newGcFixture(t)
		f.makeRun("20261101-000001", runOpts{finishedAt: day(9), artifacts: true})
		runDir := filepath.Join(f.repo, ".kalfa", "runs", "20261101-000001")

		without := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		if findPath(without.Candidates[0].Paths, KindArtifacts) != nil {
			t.Fatal("artifacts listed without --artifacts")
		}
		ApplyGc(without)
		if !existsPath(filepath.Join(runDir, "artifacts")) {
			t.Fatal("artifacts removed without --artifacts")
		}

		plan := mustPlan(t, f, Options{Keep: intp(0), Artifacts: true, Now: NOW, IsAlive: dead})
		artifacts := findPath(plan.Candidates[0].Paths, KindArtifacts)
		if artifacts.Bytes < 500 {
			t.Fatalf("bytes = %d, want >= 500", artifacts.Bytes)
		}
		results := ApplyGc(plan)
		equal(t, "artifacts result", findResult(results, KindArtifacts).Result, "removed")
		if existsPath(filepath.Join(runDir, "artifacts")) {
			t.Fatal("artifacts stayed")
		}
		var record struct {
			RunID string `json:"runId"`
		}
		if err := json.Unmarshal([]byte(readText(t, filepath.Join(runDir, "state.json"))), &record); err != nil {
			t.Fatal(err)
		}
		equal(t, "runId", record.RunID, "20261101-000001")
	})

	t.Run("refuses a path that resolves outside the worktree root and state directory, and leaves its target untouched", func(t *testing.T) {
		f := newGcFixture(t)
		outside := filepath.Join(f.base, "precious")
		writeFile(t, filepath.Join(outside, "keep.txt"), "keep me\n")
		f.makeRun("20261101-000001", runOpts{finishedAt: day(9), noWorktree: true})
		link := filepath.Join(f.wtRoot, "20261101-000001")
		junction(t, outside, link)
		before := f.branches()

		plan := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		entry := findPath(plan.Candidates[0].Paths, KindWorktree)
		equal(t, "skip", entry.Skip, OUTSIDE_ROOTS)
		equal(t, "bytes", entry.Bytes, int64(0))

		results := ApplyGc(plan)
		equal(t, "results", results, []GcResult{
			{RunID: "20261101-000001", Kind: KindWorktree, Path: entry.Path, Result: "skipped: " + OUTSIDE_ROOTS},
		})
		equal(t, "keep.txt", readText(t, filepath.Join(outside, "keep.txt")), "keep me\n")
		if !existsPath(link) {
			t.Fatal("the link is gone")
		}
		equal(t, "branches", f.branches(), before)
	})

	t.Run("re-checks containment at removal: a path swapped for a link after planning is refused", func(t *testing.T) {
		f := newGcFixture(t)
		outside := filepath.Join(f.base, "precious")
		writeFile(t, filepath.Join(outside, "keep.txt"), "keep me\n")
		f.makeRun("20261101-000001", runOpts{finishedAt: day(9), noWorktree: true})
		dir := filepath.Join(f.wtRoot, "20261101-000001")
		mkdirAll(t, dir)
		plan := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		equal(t, "skip", plan.Candidates[0].Paths[0].Skip, "")

		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		junction(t, outside, dir)
		equal(t, "result", ApplyGc(plan)[0].Result, "skipped: "+OUTSIDE_ROOTS)
		equal(t, "keep.txt", readText(t, filepath.Join(outside, "keep.txt")), "keep me\n")
	})

	t.Run("refuses a link under the root that leads to another run's worktree, and leaves that worktree registered", func(t *testing.T) {
		f := newGcFixture(t)
		kept := f.makeRun("20261101-000002", runOpts{finishedAt: day(8)})
		f.makeRun("20261101-000001", runOpts{finishedAt: day(9), noWorktree: true})
		link := filepath.Join(f.wtRoot, "20261101-000001")
		junction(t, kept, link)
		before := f.branches()

		plan := mustPlan(t, f, Options{
			Keep:            intp(0),
			Now:             NOW,
			IsAlive:         dead,
			ProtectedRunIDs: map[string]bool{"20261101-000002": true},
		})
		equal(t, "candidates", candidateIDs(plan), []string{"20261101-000001"})
		entry := findPath(plan.Candidates[0].Paths, KindWorktree)
		equal(t, "skip", entry.Skip, THROUGH_LINK)
		equal(t, "bytes", entry.Bytes, int64(0))

		equal(t, "results", ApplyGc(plan), []GcResult{
			{RunID: "20261101-000001", Kind: KindWorktree, Path: entry.Path, Result: "skipped: " + THROUGH_LINK},
		})
		if !existsPath(filepath.Join(kept, "seed.txt")) {
			t.Fatal("the kept worktree lost seed.txt")
		}
		if !strings.Contains(gitIn(t, f.repo, "worktree", "list", "--porcelain"), "20261101-000002") {
			t.Fatal("the kept worktree is no longer registered")
		}
		equal(t, "branches", f.branches(), before)
	})

	t.Run("re-checks for links at removal: a run worktree swapped for a link to a kept worktree after planning is refused", func(t *testing.T) {
		f := newGcFixture(t)
		kept := f.makeRun("20261101-000002", runOpts{finishedAt: day(8)})
		f.makeRun("20261101-000001", runOpts{finishedAt: day(9), noWorktree: true})
		dir := filepath.Join(f.wtRoot, "20261101-000001")
		mkdirAll(t, dir)
		plan := mustPlan(t, f, Options{
			Keep:            intp(0),
			Now:             NOW,
			IsAlive:         dead,
			ProtectedRunIDs: map[string]bool{"20261101-000002": true},
		})
		equal(t, "skip", plan.Candidates[0].Paths[0].Skip, "")

		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		junction(t, kept, dir)
		equal(t, "result", ApplyGc(plan)[0].Result, "skipped: "+THROUGH_LINK)
		if !existsPath(filepath.Join(kept, "seed.txt")) {
			t.Fatal("the kept worktree lost seed.txt")
		}
		if !strings.Contains(gitIn(t, f.repo, "worktree", "list", "--porcelain"), "20261101-000002") {
			t.Fatal("the kept worktree is no longer registered")
		}
	})

	t.Run("fails closed on a malformed run lock: nothing is planned or removed", func(t *testing.T) {
		f := newGcFixture(t)
		run := f.makeRun("20261101-000001", runOpts{finishedAt: day(9)})
		writeFile(t, filepath.Join(f.repo, ".kalfa", "run.lock"), `{"pid": 4242`)

		alive := func(int) bool { return true }
		var malformed *state.MalformedLockError
		if _, err := PlanGc(f.repo, f.isolation(), Options{Keep: intp(0), Now: NOW, IsAlive: alive}); !errors.As(err, &malformed) {
			t.Fatalf("PlanGc err = %v, want *state.MalformedLockError", err)
		}
		if _, err := CollectGarbage(f.repo, f.isolation(), Options{Keep: intp(0), Now: NOW, IsAlive: alive}); !errors.As(err, &malformed) {
			t.Fatalf("CollectGarbage err = %v, want *state.MalformedLockError", err)
		}
		if !existsPath(run) {
			t.Fatal("the run worktree was removed")
		}
	})

	t.Run("removes a leftover directory under the root that git does not list as a worktree, and keeps every branch", func(t *testing.T) {
		f := newGcFixture(t)
		f.makeRun("20261101-000001", runOpts{finishedAt: day(9), noWorktree: true})
		dir := filepath.Join(f.wtRoot, "20261101-000001")
		writeFile(t, filepath.Join(dir, "node_modules", "x", "index.js"), "module.exports = 1;\n")
		before := f.branches()
		results := ApplyGc(mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead}))
		var got []string
		for _, r := range results {
			got = append(got, r.Result)
		}
		equal(t, "results", got, []string{"removed"})
		if existsPath(dir) {
			t.Fatal("the leftover directory stayed")
		}
		equal(t, "branches", f.branches(), before)
	})
}

const QUEUE = "20261101-120000"

// endedChain is a finished chain file naming its runs, as
// `.kalfa/auto/<chainId>.json`.
func (f *gcFixture) endedChain(id string, runs []string) {
	rounds := []any{}
	for _, runID := range runs {
		rounds = append(rounds, map[string]any{"runId": runID})
	}
	writeJSON(f.t, filepath.Join(f.repo, ".kalfa", "auto", id+".json"),
		map[string]any{"chainId": id, "startedAt": day(9), "runs": rounds, "endReason": "converged"})
}

// queueState is `.kalfa/queue/<QUEUE>.json`: G1 and G2 done on their
// chains, G3 still pending; ended when ended.
func (f *gcFixture) queueState(ended bool) {
	pending := "pending"
	if ended {
		pending = "skipped"
	}
	doc := map[string]any{
		"version": 1, "queueId": QUEUE, "startedAt": day(9), "baseSha": gitIn(f.t, f.repo, "rev-parse", "HEAD"), "baseBranch": "main",
		"initialPlan": map[string]any{"chainId": "20261101-000001", "endReason": "converged", "costUsd": 0},
		"goals": []any{
			map[string]any{"id": "G1", "goal": "one", "status": "done", "chainId": "20261101-000002", "endReason": "converged"},
			map[string]any{"id": "G2", "goal": "two", "status": "done", "chainId": "20261101-000004", "endReason": "converged"},
			map[string]any{"id": "G3", "goal": "three", "status": pending},
			map[string]any{"id": "G4", "goal": "four", "status": pending},
		},
		"costUsd": 0,
	}
	if ended {
		doc["endReason"] = "no_pending"
		doc["finishedAt"] = day(4)
	}
	writeJSON(f.t, filepath.Join(f.repo, ".kalfa", "queue", QUEUE+".json"), doc)
}

func TestKalfaGcAndQueues(t *testing.T) {
	t.Run("never lists the runs of an unfinished queue's goal chains, and lists them once the queue has ended", func(t *testing.T) {
		f := newGcFixture(t)
		runs := []string{"20261101-000001", "20261101-000002", "20261101-000003", "20261101-000004"}
		var paths []string
		for i, id := range runs {
			paths = append(paths, f.makeRun(id, runOpts{finishedAt: day(float64(9 - i)), tasks: []string{"T1"}}))
		}
		outsider := f.makeRun("20261101-000009", runOpts{finishedAt: day(3)})
		f.endedChain("20261101-000001", []string{"20261101-000001"})
		f.endedChain("20261101-000002", []string{"20261101-000002", "20261101-000003"})
		f.endedChain("20261101-000004", []string{"20261101-000004"})
		f.queueState(false)

		plan := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		equal(t, "candidates", candidateIDs(plan), []string{"20261101-000009"})
		why := keptWhy(plan)
		for _, id := range runs {
			equal(t, "why "+id, why[id], "in unfinished queue "+QUEUE)
		}
		ApplyGc(plan)
		for _, p := range paths {
			if !existsPath(p) || !existsPath(filepath.Join(p+".tasks", "T1")) {
				t.Fatalf("%s or its task worktree was removed", p)
			}
		}
		if existsPath(outsider) {
			t.Fatal("the outsider stayed")
		}

		f.queueState(true)
		ended := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		// The outsider's state.json stays, so it is listed again, with nothing left on disk.
		equal(t, "candidates", candidateIDs(ended), append(append([]string{}, runs...), "20261101-000009"))
		for _, r := range ApplyGc(ended) {
			if r.Result != "removed" {
				t.Fatalf("result %+v, want removed", r)
			}
		}
		for _, p := range paths {
			if existsPath(p) {
				t.Fatalf("%s stayed", p)
			}
		}
	})

	t.Run("keeps an unfinished queue's planning worktrees, and lists them with no run once it has ended", func(t *testing.T) {
		f := newGcFixture(t)
		plan1 := filepath.Join(f.wtRoot, QUEUE+"-G1-plan")
		gitIn(t, f.repo, "worktree", "add", "-q", "--detach", plan1, "HEAD")
		// The owner token the queue writes into the admin dir (ADR 0132).
		writeFile(t, filepath.Join(gitIn(t, plan1, "rev-parse", "--absolute-git-dir"), "kalfa-queue-owner"), QUEUE+"-0f6c\n")
		// A clean user worktree and a plain directory at planning paths carry no token: never removed.
		userTree := filepath.Join(f.wtRoot, QUEUE+"-G3-plan")
		gitIn(t, f.repo, "worktree", "add", "-q", "--detach", userTree, "HEAD")
		plainDir := filepath.Join(f.wtRoot, QUEUE+"-G4-plan")
		writeFile(t, filepath.Join(plainDir, "mine.txt"), "mine\n")
		// A planning path that leads outside the roots is refused, as for any run path.
		elsewhere := filepath.Join(f.base, "elsewhere")
		writeFile(t, filepath.Join(elsewhere, "keep.txt"), "keep\n")
		plan2 := filepath.Join(f.wtRoot, QUEUE+"-G2-plan")
		junction(t, elsewhere, plan2)
		f.queueState(false)

		open := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		equal(t, "candidates", open.Candidates, []GcCandidate{})
		ApplyGc(open)
		if !existsPath(plan1) {
			t.Fatal("plan1 was removed while the queue is unfinished")
		}

		f.queueState(true)
		ended := mustPlan(t, f, Options{Keep: intp(0), Now: NOW, IsAlive: dead})
		if len(ended.Candidates) != 1 {
			t.Fatalf("candidates = %+v, want one", ended.Candidates)
		}
		candidate := ended.Candidates[0]
		equal(t, "runId", candidate.RunID, "")
		equal(t, "queueId", candidate.QueueID, QUEUE)
		var got [][3]string
		for _, p := range candidate.Paths {
			got = append(got, [3]string{string(p.Kind), p.Path, p.Skip})
		}
		equal(t, "paths", got, [][3]string{
			{"worktree", plan1, ""},
			{"worktree", plan2, OUTSIDE_ROOTS},
			{"worktree", userTree, NOT_QUEUE_OWNED},
			{"worktree", plainDir, NOT_QUEUE_OWNED},
		})
		results := ApplyGc(ended)
		var gotResults [][3]string
		for _, r := range results {
			gotResults = append(gotResults, [3]string{r.QueueID, r.RunID, r.Result})
		}
		equal(t, "results", gotResults, [][3]string{
			{QUEUE, "", "removed"},
			{QUEUE, "", "skipped: " + OUTSIDE_ROOTS},
			{QUEUE, "", "skipped: " + NOT_QUEUE_OWNED},
			{QUEUE, "", "skipped: " + NOT_QUEUE_OWNED},
		})
		if existsPath(plan1) {
			t.Fatal("plan1 stayed")
		}
		if !existsPath(userTree) {
			t.Fatal("the user's worktree was removed")
		}
		equal(t, "mine.txt", readText(t, filepath.Join(plainDir, "mine.txt")), "mine\n")
		equal(t, "keep.txt", readText(t, filepath.Join(elsewhere, "keep.txt")), "keep\n")
		if strings.Contains(gitIn(t, f.repo, "worktree", "list"), "-G1-plan") {
			t.Fatal("git still lists plan1")
		}
	})
}

func TestIsolationGc(t *testing.T) {
	const minimal = "agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n"

	t.Run("is optional: the repository kalfa.yaml and a config without it load, and absent means no auto collection", func(t *testing.T) {
		own, _, err := config.LoadConfig(filepath.Join("..", ".."), "")
		if err != nil {
			t.Fatal(err)
		}
		if own.Isolation.GC != nil && own.Isolation.GC.Auto {
			t.Fatal("the repository config collects automatically")
		}

		f := newGcFixture(t)
		writeFile(t, filepath.Join(f.repo, "kalfa.yaml"), minimal)
		loaded, _, err := config.LoadConfig(f.repo, "")
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Isolation.GC != nil {
			t.Fatalf("gc = %+v, want absent", loaded.Isolation.GC)
		}
		var raw any
		if err := yaml.Unmarshal([]byte(minimal), &raw); err != nil {
			t.Fatal(err)
		}
		parsed, issues := config.Parse(raw)
		if len(issues) > 0 {
			t.Fatalf("issues: %v", issues)
		}
		equal(t, "loaded", loaded, parsed)

		marshal := func(v any) string {
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		empty, issues := config.ParseIsolation(map[string]any{"gc": map[string]any{}})
		if len(issues) > 0 || marshal(empty.GC) != `{"auto":false}` {
			t.Fatalf("gc {} = %s %v", marshal(empty.GC), issues)
		}
		full, issues := config.ParseIsolation(map[string]any{"gc": map[string]any{"keep": 0, "older_than_days": 1.5, "artifacts": true, "auto": true}})
		if len(issues) > 0 || marshal(full.GC) != `{"keep":0,"older_than_days":1.5,"artifacts":true,"auto":true}` {
			t.Fatalf("gc = %s %v", marshal(full.GC), issues)
		}
		for _, bad := range []map[string]any{{"keep": 1.5}, {"keep": -1}, {"older_than_days": -1}, {"kep": 1}} {
			if _, issues := config.ParseIsolation(map[string]any{"gc": bad}); len(issues) == 0 {
				t.Errorf("gc %v parsed", bad)
			}
		}
	})
}
