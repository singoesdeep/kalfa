package runner

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/git"
)

func TestTasksRootFor(t *testing.T) {
	t.Parallel()
	a := t.TempDir()
	if got, want := TasksRootFor(filepath.Join(a, "r1")), filepath.Join(a, "r1.tasks"); got != want {
		t.Fatalf("TasksRootFor = %q, want %q", got, want)
	}
	if got, want := TasksRootFor(filepath.Join(a, "wt", "20261101-000001")), filepath.Join(a, "wt", "20261101-000001.tasks"); got != want {
		t.Fatalf("TasksRootFor = %q, want %q", got, want)
	}
}

// tests/parallel.test.ts "runShare: grants held by others are taken, the
// rest is split with those still to ask".
func TestRunShare(t *testing.T) {
	t.Parallel()
	host := newLaneHost(3, "b", filepath.Join(t.TempDir(), "w"))
	for _, id := range []string{"A", "B", "C"} {
		host.start(id)
	}
	near := func(got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 0.005 {
			t.Fatalf("runShare = %v, want %v", got, want)
		}
	}
	near(host.runShare("A", 9), 3)
	host.setGrant("A", 3)
	near(host.runShare("B", 9), 3)
	host.setGrant("B", 3)
	near(host.runShare("C", 9), 3)
	// A asks again for its review, holding 1 spent: the others' 6 are taken.
	host.setGrant("C", 3)
	near(host.runShare("A", 8), 2)
	// Grants held by others past what is left leave nothing.
	near(host.runShare("A", 5), 0)
}

// The grant bookkeeping providerInvoker, the attempt loop and runLanes do in
// runner.ts.
func TestLaneHostGrants(t *testing.T) {
	t.Parallel()
	host := newLaneHost(2, "b", filepath.Join(t.TempDir(), "w"))
	host.start("A")
	host.spend("A", 1)
	if _, ok := host.grantOf("A"); ok {
		t.Fatal("spend gave a grant to a task holding none")
	}
	host.setGrant("A", 2)
	host.spend("A", 0.5)
	if g, _ := host.grantOf("A"); g != 1.5 {
		t.Fatalf("grant after spend = %v, want 1.5", g)
	}
	host.spend("A", 5)
	if g, _ := host.grantOf("A"); g != 0 {
		t.Fatalf("grant after overspend = %v, want 0", g)
	}
	host.clearGrant("A")
	if _, ok := host.grantOf("A"); ok {
		t.Fatal("clearGrant left the grant")
	}
	host.setGrant("A", 1)
	host.finish("A")
	if _, ok := host.grantOf("A"); ok || host.runningCount() != 0 {
		t.Fatal("finish left the task running or its grant held")
	}
}

func TestLaneHostLandings(t *testing.T) {
	t.Parallel()
	host := newLaneHost(2, "b", filepath.Join(t.TempDir(), "w"))
	host.addLanding("T1", "a", landingLanded)
	seq := host.landingCount()
	host.addLanding("T2", "b", landingLanded)
	host.addLanding("T2", "c", landingReverted)
	host.addLanding("T3", "d", landingLanded)
	if got, want := host.landedSince(seq), []string{"T2", "T3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("landedSince = %q, want %q", got, want)
	}
	if got := host.landedSince(host.landingCount()); len(got) != 0 {
		t.Fatalf("landedSince(now) = %q", got)
	}
}

// Lanes are goroutines in Go: the host's maps take concurrent callers.
func TestLaneHostConcurrentCallers(t *testing.T) {
	t.Parallel()
	host := newLaneHost(8, "b", filepath.Join(t.TempDir(), "w"))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := string(rune('A' + i))
			host.start(id)
			for range 100 {
				host.setGrant(id, host.runShare(id, 10))
				host.spend(id, 0.01)
				host.addLanding(id, "x", landingLanded)
			}
			host.finish(id)
		}()
	}
	wg.Wait()
	if host.landingCount() != 800 || host.runningCount() != 0 {
		t.Fatalf("landings = %d, running = %d", host.landingCount(), host.runningCount())
	}
}

// tests/parallel.test.ts "Mutex: one holder at a time, in order".
func TestLaneLock(t *testing.T) {
	t.Parallel()
	var lock laneLock
	var mu sync.Mutex
	order := []string{}
	push := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}
	aIn := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		lock.run(func() {
			push("a+")
			close(aIn)
			time.Sleep(20 * time.Millisecond)
			push("a-")
		})
	}()
	<-aIn
	busyInB := false
	go func() {
		defer wg.Done()
		lock.run(func() {
			busyInB = lock.busy()
			push("b+")
			push("b-")
		})
	}()
	wg.Wait()
	if want := []string{"a+", "a-", "b+", "b-"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %q, want %q", order, want)
	}
	if !busyInB {
		t.Fatal("busy was false inside a held section")
	}
	if lock.busy() {
		t.Fatal("busy after every holder returned")
	}
}

// Holders run in the order they arrived, not whichever the scheduler wakes.
func TestLaneLockArrivalOrder(t *testing.T) {
	t.Parallel()
	var lock laneLock
	release := make(chan struct{})
	held := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		lock.run(func() {
			close(held)
			<-release
		})
	}()
	<-held
	var mu sync.Mutex
	order := []int{}
	for i := range 5 {
		lock.mu.Lock()
		previous := lock.tail
		lock.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			lock.run(func() {
				mu.Lock()
				order = append(order, i)
				mu.Unlock()
			})
		}()
		// run takes its place in the queue before it waits: the next caller
		// starts only once this one has.
		deadline := time.Now().Add(5 * time.Second)
		for {
			lock.mu.Lock()
			queued := lock.tail != previous
			lock.mu.Unlock()
			if queued {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("caller %d never queued", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	close(release)
	wg.Wait()
	if want := []int{0, 1, 2, 3, 4}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestLaneBranchNames(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"T1":       "kalfa/r1--T1",
		"a..b":     "kalfa/r1--a_b",
		".hidden":  "kalfa/r1--_hidden",
		"x.lock":   "kalfa/r1--x_lock",
		"..x.lock": "kalfa/r1--_x_lock",
	}
	for id, want := range cases {
		if got := laneBranch("kalfa/r1", id); got != want {
			t.Errorf("laneBranch(%q) = %q, want %q", id, got, want)
		}
	}
	if got := blockedBranchFor("kalfa/r1", "T1"); got != "kalfa/r1--T1-blocked" {
		t.Errorf("blockedBranchFor = %q", got)
	}
	if got := interruptedBranchFor("kalfa/r1", "T1"); got != "kalfa/r1--T1-interrupted" {
		t.Errorf("interruptedBranchFor = %q", got)
	}
}

// newLaneRepo is a run worktree on branch kalfa/r1 at <tmp>/w, so its tasks
// root <tmp>/w.tasks sits beside it as in a real run.
func newLaneRepo(t *testing.T) (*laneHost, string) {
	t.Helper()
	runDir := filepath.Join(t.TempDir(), "w")
	runnerTemplate.copyTo(t, runDir)
	gitIn(t, runDir, "checkout", "-q", "-b", "kalfa/r1")
	return newLaneHost(2, "kalfa/r1", runDir), runDir
}

// tests/parallel.test.ts "overlaps two independent tasks and lands each as
// its own commit": each task's worktree is under the tasks root, on its own
// branch, and is gone afterwards.
func TestCutAndDiscardLane(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	head := gitIn(t, runDir, "rev-parse", "HEAD")

	lane, err := host.cutLane("T1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(TasksRootFor(runDir), "T1-1"); !samePath(t, lane.worktree, want) {
		t.Fatalf("worktree = %q, want %q", lane.worktree, want)
	}
	if lane.branch != "kalfa/r1--T1" || lane.base != head || lane.cut != 1 || lane.landedSeq != 0 || lane.fresh || lane.adrsBefore != 0 {
		t.Fatalf("lane = %+v", lane)
	}
	if got := gitIn(t, lane.worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != "kalfa/r1--T1" {
		t.Fatalf("lane branch = %q", got)
	}
	if err := checkLanePath(runDir, lane.worktree); err != nil {
		t.Fatalf("checkLanePath(lane) = %v", err)
	}

	// A second cut, after a landing, starts from the new tip in a directory
	// of its own, with the landings it has seen and the ADRs already there.
	writeFile(t, filepath.Join(runDir, "docs", "adr", "0001-a.md"), "# 0001. A\n\n- **Status:** accepted\n")
	gitIn(t, runDir, "add", "--all")
	gitIn(t, runDir, "commit", "-q", "-m", "landed")
	host.addLanding("T2", gitIn(t, runDir, "rev-parse", "HEAD"), landingLanded)
	if err := host.discardLane(lane.worktree, lane.branch); err != nil {
		t.Fatal(err)
	}
	again, err := host.cutLane("T1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(again.worktree) != "T1-2" || again.base == head || again.landedSeq != 1 || again.adrsBefore != 1 {
		t.Fatalf("second cut = %+v", again)
	}

	if err := host.discardLane(again.worktree, again.branch); err != nil {
		t.Fatal(err)
	}
	if exists(again.worktree) || exists(lane.worktree) {
		t.Fatal("a lane worktree survived its discard")
	}
	if git.BranchExists(runDir, "kalfa/r1--T1") {
		t.Fatal("the lane branch survived its discard")
	}
	if strings.Contains(gitIn(t, runDir, "worktree", "list"), "T1-") {
		t.Fatal("git still lists a discarded lane")
	}
	// Discarding again is harmless: nothing left to remove.
	if err := discardLaneIn(runDir, again.worktree, again.branch); err != nil {
		t.Fatal(err)
	}
}

// A lane directory left on disk by an earlier cut is cleared, not reused.
func TestCutLaneOverLeftovers(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	stale := filepath.Join(TasksRootFor(runDir), "T1-1")
	writeFile(t, filepath.Join(stale, "junk.txt"), "x\n")
	lane, err := host.cutLane("T1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(lane.worktree, "junk.txt")) || !exists(filepath.Join(lane.worktree, "seed.txt")) {
		t.Fatal("the cut kept the leftover directory")
	}
}

func TestCheckLanePath(t *testing.T) {
	t.Parallel()
	runDir := filepath.Join(t.TempDir(), "w")
	if err := os.MkdirAll(filepath.Join(TasksRootFor(runDir), "T1-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkLanePath(runDir, filepath.Join(TasksRootFor(runDir), "T1-1")); err != nil {
		t.Fatalf("inside: %v", err)
	}
	for _, outside := range []string{runDir, TasksRootFor(runDir), filepath.Join(filepath.Dir(runDir), "elsewhere")} {
		err := checkLanePath(runDir, outside)
		if err == nil || !strings.Contains(err.Error(), "generated path is outside the worktree") {
			t.Errorf("checkLanePath(%q) = %v", outside, err)
		}
	}
	// The tasks root reached through a link is refused.
	linked := filepath.Join(t.TempDir(), "w")
	target := t.TempDir()
	junction(t, target, TasksRootFor(linked))
	err := checkLanePath(linked, filepath.Join(TasksRootFor(linked), "T1-1"))
	if err == nil || !strings.Contains(err.Error(), "generated path contains a symbolic link") {
		t.Fatalf("checkLanePath through a link = %v", err)
	}
}

func TestParkLaneWork(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	lane, err := host.cutLane("T1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := host.parkTaskWork(lane, "T1", "kalfa: T1 blocked"); got != "" {
		t.Fatalf("parked an untouched lane on %q", got)
	}
	writeFile(t, filepath.Join(lane.worktree, "work.txt"), "w\n")
	got := host.parkTaskWork(lane, "T1", "kalfa: T1 blocked")
	if got != "kalfa/r1--T1-blocked" {
		t.Fatalf("parked on %q", got)
	}
	if subject := gitIn(t, runDir, "log", "-1", "--format=%s", got); subject != "kalfa: T1 blocked" {
		t.Fatalf("parked commit = %q", subject)
	}
	if files := gitIn(t, runDir, "show", "--name-only", "--format=", got); files != "work.txt" {
		t.Fatalf("parked files = %q", files)
	}
	// The run branch is untouched.
	if gitIn(t, runDir, "rev-parse", "HEAD") != lane.base {
		t.Fatal("parking moved the run branch")
	}
	if parkLaneWork(runDir, filepath.Join(runDir, "gone"), lane.base, "x", "m") != "" {
		t.Fatal("parked a lane that does not exist")
	}
}

func TestRestoreBookkeeping(t *testing.T) {
	t.Parallel()
	dir := newRunnerRepo(t)
	writeFile(t, filepath.Join(dir, "TASKS.md"), "board\n")
	writeFile(t, filepath.Join(dir, "BLOCKED.md"), "# Blocked\n\nold\n")
	gitIn(t, dir, "add", "--all")
	gitIn(t, dir, "commit", "-q", "-m", "bookkeeping")

	writeFile(t, filepath.Join(dir, "TASKS.md"), "rewritten\n")
	writeFile(t, filepath.Join(dir, "BLOCKED.md"), "# Blocked\n\nold\n\n## T2\nnew\n")
	writeFile(t, filepath.Join(dir, "docs", "adr", "README.md"), "index\n")
	writeFile(t, filepath.Join(dir, "work.txt"), "w\n")

	note, err := restoreBookkeeping(dir)
	if err != nil {
		t.Fatal(err)
	}
	if note != "\n\n## T2\nnew\n" {
		t.Fatalf("blocked note = %q", note)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "TASKS.md")); string(b) != "board\n" {
		t.Fatalf("TASKS.md = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "BLOCKED.md")); string(b) != "# Blocked\n\nold\n" {
		t.Fatalf("BLOCKED.md = %q", b)
	}
	if exists(filepath.Join(dir, "docs", "adr", "README.md")) {
		t.Fatal("the untracked ADR index survived")
	}
	if !exists(filepath.Join(dir, "work.txt")) {
		t.Fatal("the task's own work was taken out")
	}

	// A BLOCKED.md the worker rewrote rather than appended to is the note.
	writeFile(t, filepath.Join(dir, "BLOCKED.md"), "replaced\n")
	if note, err := restoreBookkeeping(dir); err != nil || note != "replaced\n" {
		t.Fatalf("note = %q, %v", note, err)
	}
	// Nothing changed: no note.
	if note, err := restoreBookkeeping(dir); err != nil || note != "" {
		t.Fatalf("note = %q, %v", note, err)
	}
}

// tests/parallel.test.ts "never removes a file through a linked ADR
// directory when a lane lands".
func TestRestoreBookkeepingRefusesLinkedAdrDir(t *testing.T) {
	t.Parallel()
	dir := newRunnerRepo(t)
	userAdr := filepath.Join(t.TempDir(), "user-adr")
	userIndex := filepath.Join(userAdr, "README.md")
	writeFile(t, userIndex, "the user's index\n")
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	junction(t, userAdr, filepath.Join(dir, "docs", "adr"))

	_, err := restoreBookkeeping(dir)
	if err == nil || !strings.Contains(err.Error(), "generated path contains a symbolic link") {
		t.Fatalf("restoreBookkeeping = %v", err)
	}
	if b, _ := os.ReadFile(userIndex); string(b) != "the user's index\n" {
		t.Fatalf("the user's index = %q", b)
	}
	if _, err := renumberAdrs(dir, newRunnerRepo(t)); err == nil || !strings.Contains(err.Error(), "generated path contains a symbolic link") {
		t.Fatalf("renumberAdrs = %v", err)
	}
}

func writeAdr(t *testing.T, dir, file, body string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "docs", "adr", file), body)
}

func readIn(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func adrFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := adr.ReadAdrs(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.File)
	}
	return out
}

// landAdr commits a record on the run branch: another lane that landed.
func landAdr(t *testing.T, runDir, file, body string) {
	t.Helper()
	writeAdr(t, runDir, file, body)
	gitIn(t, runDir, "add", "--all")
	gitIn(t, runDir, "commit", "-q", "-m", "landed "+file)
}

// tests/parallel.test.ts "gives two tasks that both wrote ADR 0001
// different numbers".
func TestRenumberAdrsTwoLanesWroteTheSameNumber(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	lane, err := host.cutLane("T2", 1)
	if err != nil {
		t.Fatal(err)
	}
	landAdr(t, runDir, "0001-choice.md", "# 0001. Use A\n\n- **Status:** accepted\n- **Task:** T1\n\n## Context\nsee 0001\n")
	writeAdr(t, lane.worktree, "0001-choice.md", "# 0001. Use B\n\n- **Status:** accepted\n- **Task:** T2\n\n## Context\nsee 0001\n")

	got, err := renumberAdrs(lane.worktree, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []adr.AdrRenumbering{{From: "0001-choice.md", To: "0002-choice.md"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("renumbered = %+v, want %+v", got, want)
	}
	if files := adrFiles(t, lane.worktree); !reflect.DeepEqual(files, []string{"0002-choice.md"}) {
		t.Fatalf("lane records = %q", files)
	}
	text := readIn(t, lane.worktree, "docs/adr/0002-choice.md")
	if !strings.HasPrefix(text, "# 0002. Use B") || !strings.Contains(text, "see 0002") {
		t.Fatalf("renumbered record = %q", text)
	}
}

// No clash, nothing renumbered: a lane alone keeps the numbers it was told.
func TestRenumberAdrsWithoutAClash(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	lane, err := host.cutLane("T1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := renumberAdrs(lane.worktree, runDir); err != nil || len(got) != 0 {
		t.Fatalf("no records: %+v, %v", got, err)
	}
	writeAdr(t, lane.worktree, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n")
	if got, err := renumberAdrs(lane.worktree, runDir); err != nil || len(got) != 0 {
		t.Fatalf("no clash: %+v, %v", got, err)
	}
	if files := adrFiles(t, lane.worktree); !reflect.DeepEqual(files, []string{"0001-a.md"}) {
		t.Fatalf("lane records = %q", files)
	}
}

// tests/parallel.test.ts "renumbers every record a lane wrote, and its
// cross-references, without chaining".
func TestRenumberAdrsSeveralRecordsWithoutChaining(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	lane, err := host.cutLane("T2", 1)
	if err != nil {
		t.Fatal(err)
	}
	landAdr(t, runDir, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n- **Task:** T1\n")
	// Told 0001 for its first decision and 0002 for its second.
	writeAdr(t, lane.worktree, "0001-b.md", "# 0001. B\n\n- **Status:** accepted\n- **Task:** T2\n\nsee 0002\n")
	writeAdr(t, lane.worktree, "0002-c.md", "# 0002. C\n\n- **Status:** accepted\n- **Task:** T2\n\nrefines 0001\n")

	got, err := renumberAdrs(lane.worktree, runDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []adr.AdrRenumbering{{From: "0001-b.md", To: "0002-b.md"}, {From: "0002-c.md", To: "0003-c.md"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("renumbered = %+v, want %+v", got, want)
	}
	b := readIn(t, lane.worktree, "docs/adr/0002-b.md")
	c := readIn(t, lane.worktree, "docs/adr/0003-c.md")
	if !strings.HasPrefix(b, "# 0002. B") || !strings.Contains(b, "see 0003") {
		t.Fatalf("0002-b.md = %q", b)
	}
	if !strings.HasPrefix(c, "# 0003. C") || !strings.Contains(c, "refines 0002") {
		t.Fatalf("0003-c.md = %q", c)
	}
	if exists(filepath.Join(lane.worktree, "docs", "adr", "0001-b.md")) {
		t.Fatal("the old file survived")
	}
}

// tests/parallel.test.ts "rewrites the lane's references to a renumbered
// record and records the map".
func TestRewriteAdrReferences(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	lane, err := host.cutLane("T2", 1)
	if err != nil {
		t.Fatal(err)
	}
	landAdr(t, runDir, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n- **Task:** T1\n")
	// T1's own citation of its 0001, already on the lane's base: not T2's to
	// touch.
	writeFile(t, filepath.Join(lane.worktree, "t1.md"), "Chose A, see ADR 0001.\n")
	gitIn(t, lane.worktree, "add", "--all")
	gitIn(t, lane.worktree, "commit", "-q", "-m", "t1")
	base := gitIn(t, lane.worktree, "rev-parse", "HEAD")

	writeAdr(t, lane.worktree, "0001-b.md", "# 0001. B\n\n- **Status:** accepted\n- **Task:** T2\n")
	writeFile(t, filepath.Join(lane.worktree, "src", "b.ts"), "// Retries are capped (ADR 0001).\nexport const CODE = \"0001\";\n")
	writeFile(t, filepath.Join(lane.worktree, "docs", "b.md"), "Why: [the choice](adr/0001-b.md).\n")
	writeFile(t, filepath.Join(lane.worktree, "bin.dat"), "ADR 0001\x00")

	renumbered, err := renumberAdrs(lane.worktree, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []adr.AdrRenumbering{{From: "0001-b.md", To: "0002-b.md"}}; !reflect.DeepEqual(renumbered, want) {
		t.Fatalf("renumbered = %+v", renumbered)
	}
	rewritten, err := rewriteAdrReferences(lane.worktree, base, renumbered)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"docs/b.md", "src/b.ts"}; !reflect.DeepEqual(rewritten, want) {
		t.Fatalf("rewritten = %q, want %q", rewritten, want)
	}
	if got := readIn(t, lane.worktree, "src/b.ts"); got != "// Retries are capped (ADR 0002).\nexport const CODE = \"0001\";\n" {
		t.Fatalf("src/b.ts = %q", got)
	}
	if got := readIn(t, lane.worktree, "docs/b.md"); got != "Why: [the choice](adr/0002-b.md).\n" {
		t.Fatalf("docs/b.md = %q", got)
	}
	if got := readIn(t, lane.worktree, "t1.md"); got != "Chose A, see ADR 0001.\n" {
		t.Fatalf("t1.md = %q", got)
	}
	if got := readIn(t, lane.worktree, "bin.dat"); got != "ADR 0001\x00" {
		t.Fatalf("bin.dat = %q", got)
	}
	if got, err := rewriteAdrReferences(lane.worktree, base, nil); err != nil || len(got) != 0 {
		t.Fatalf("nothing renumbered: %q, %v", got, err)
	}
}

// A link the lane added is never followed: its target may be outside.
func TestRewriteAdrReferencesSkipsLinks(t *testing.T) {
	t.Parallel()
	host, runDir := newLaneRepo(t)
	lane, err := host.cutLane("T2", 1)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	writeFile(t, filepath.Join(outside, "note.md"), "see ADR 0001\n")
	junction(t, outside, filepath.Join(lane.worktree, "linked"))
	landAdr(t, runDir, "0001-a.md", "# 0001. A\n\n- **Status:** accepted\n")
	writeAdr(t, lane.worktree, "0001-b.md", "# 0001. B\n\n- **Status:** accepted\n")
	renumbered, err := renumberAdrs(lane.worktree, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rewriteAdrReferences(lane.worktree, lane.base, renumbered); err != nil {
		t.Fatal(err)
	}
	if got := readIn(t, outside, "note.md"); got != "see ADR 0001\n" {
		t.Fatalf("followed a link out of the lane: %q", got)
	}
}

func TestRestoreTree(t *testing.T) {
	t.Parallel()
	dir := newRunnerRepo(t)
	writeFile(t, filepath.Join(dir, "mine.txt"), "already there\n")
	lines, err := git.StatusLines(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]bool{}
	for _, l := range lines {
		before[l] = true
	}
	// What a gate left behind.
	writeFile(t, filepath.Join(dir, "seed.txt"), "changed\n")
	writeFile(t, filepath.Join(dir, "out", "report.txt"), "r\n")

	if err := restoreTree(dir, before); err != nil {
		t.Fatal(err)
	}
	if got := readIn(t, dir, "seed.txt"); got != "seed\n" {
		t.Fatalf("seed.txt = %q", got)
	}
	if exists(filepath.Join(dir, "out", "report.txt")) {
		t.Fatal("the gate's output survived")
	}
	if got := readIn(t, dir, "mine.txt"); got != "already there\n" {
		t.Fatal("restoreTree removed what was there before")
	}
}

// junction is symlinkSync(target, link, 'junction'): a junction on Windows,
// a symbolic link elsewhere.
func junction(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		ra = a
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		rb = b
	}
	return strings.EqualFold(filepath.Clean(ra), filepath.Clean(rb))
}
