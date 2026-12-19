package process

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gateSlotDirTestEnv names the slot directory the "gateslot" helper locks in.
const gateSlotDirTestEnv = "KALFA_PROCESS_TEST_SLOTDIR"

// holdGateSlot is the "gateslot" helper: it takes the one slot of the
// directory gateSlotDirTestEnv names, prints "ready", and sleeps until it is
// killed, never releasing the slot itself.
func holdGateSlot() int {
	slots := &MachineGateSlots{Dir: os.Getenv(gateSlotDirTestEnv), N: 1, Retry: 20 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	slot, _, err := slots.Acquire(ctx, GateSlotHolder{
		PID: os.Getpid(), Repo: `C:\elsewhere\repo`, RunID: "helper-run", TaskID: "H1", Gate: "suite",
		StartedAt: "2026-12-19T00:00:00.000Z",
	}, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	_ = slot
	fmt.Println("ready")
	time.Sleep(helperLife)
	return 0
}

// startSlotHolder starts the "gateslot" helper on dir and returns once it
// holds the slot.
func startSlotHolder(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(testBinary)
	cmd.Env = append(os.Environ(), helperEnv+"=gateslot", gateSlotDirTestEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	ready := make(chan bool, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		ready <- strings.TrimSpace(line) == "ready"
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("the helper did not take the slot")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the helper never took the slot")
	}
	return cmd
}

// ADR 0331: a slot held by a process that dies is free again without any
// cleanup, because the OS drops the dead holder's file lock; the waiter
// meanwhile names the holder from its record.
func TestGateSlotOfAKilledHolderGoesToTheNextWaiter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	holder := startSlotHolder(t, dir)
	slots := &MachineGateSlots{Dir: dir, N: 1, Retry: 20 * time.Millisecond}

	if slot, err := slots.TryAcquire(GateSlotHolder{Repo: "here"}); slot != nil || err != nil {
		t.Fatalf("a held slot was taken: %v, %v", slot, err)
	}

	waiting := make(chan []GateSlotHolder, 1)
	type result struct {
		slot   *GateSlot
		waited bool
		err    error
	}
	done := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		slot, waited, err := slots.Acquire(ctx, GateSlotHolder{PID: os.Getpid(), Repo: "here", Gate: "test"},
			func(h []GateSlotHolder) { waiting <- h })
		done <- result{slot, waited, err}
	}()
	select {
	case holders := <-waiting:
		if len(holders) != 1 || holders[0].Repo != `C:\elsewhere\repo` || holders[0].Gate != "suite" ||
			holders[0].PID != holder.Process.Pid {
			t.Fatalf("holders = %+v", holders)
		}
		if got := DescribeGateSlotHolders(holders); !strings.Contains(got, `gate suite of task H1 in C:\elsewhere\repo`) {
			t.Fatalf("described as %q", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the waiter never reported a wait")
	}
	select {
	case r := <-done:
		t.Fatalf("the slot was taken while its holder lived: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}

	// No cleanup of the lock or the record: only the kill.
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.slot == nil || !r.waited {
			t.Fatalf("after the kill: %+v", r)
		}
		r.slot.Release()
	case <-time.After(30 * time.Second):
		t.Fatal("the slot of a killed holder never came free")
	}
}

// ADR 0331: slots are per lock file, so N slots let N holders in and hold
// the next; a released slot is free at once, and its record is gone.
func TestGateSlotsCountAndRelease(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slots := &MachineGateSlots{Dir: dir, N: 2, Retry: 10 * time.Millisecond}
	a, err := slots.TryAcquire(GateSlotHolder{Repo: "a", Gate: "test"})
	if a == nil || err != nil {
		t.Fatalf("first: %v, %v", a, err)
	}
	b, err := slots.TryAcquire(GateSlotHolder{Repo: "b", Gate: "test"})
	if b == nil || err != nil {
		t.Fatalf("second: %v, %v", b, err)
	}
	if c, err := slots.TryAcquire(GateSlotHolder{Repo: "c"}); c != nil || err != nil {
		t.Fatalf("a third holder got in: %v, %v", c, err)
	}
	holders := slots.Holders()
	if len(holders) != 2 || holders[0].Repo != "a" || holders[1].Repo != "b" {
		t.Fatalf("holders = %+v", holders)
	}
	a.Release()
	if _, err := os.Stat(filepath.Join(dir, "slot-0.json")); !os.IsNotExist(err) {
		t.Fatalf("the released slot's record is still there: %v", err)
	}
	c, err := slots.TryAcquire(GateSlotHolder{Repo: "c"})
	if c == nil || err != nil {
		t.Fatalf("after a release: %v, %v", c, err)
	}
	c.Release()
	b.Release()

	ctx, cancel := context.WithCancel(context.Background())
	held, _ := slots.TryAcquire(GateSlotHolder{})
	held2, _ := slots.TryAcquire(GateSlotHolder{})
	cancel()
	if slot, waited, err := slots.Acquire(ctx, GateSlotHolder{}, nil); slot != nil || !waited || err == nil {
		t.Fatalf("a cancelled wait: %v, %v, %v", slot, waited, err)
	}
	held.Release()
	held2.Release()
}

// ADR 0331: policy.machine_gate_slots 0 takes no slot, and neither does a
// Kalfa started inside a gate that holds one; otherwise the slots live in
// GateSlotDirEnv, or the user cache directory.
func TestNewMachineGateSlots(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(GateSlotDirEnv, dir)
	t.Setenv(InGateSlotEnv, "")
	if s := NewMachineGateSlots(0); s != nil {
		t.Fatalf("machine_gate_slots 0 = %+v", s)
	}
	s := NewMachineGateSlots(2)
	if s == nil || s.Dir != dir || s.Size() != 2 {
		t.Fatalf("machine_gate_slots 2 = %+v", s)
	}
	t.Setenv(InGateSlotEnv, filepath.Join(dir, "slot-0.lock"))
	if s := NewMachineGateSlots(1); s != nil {
		t.Fatalf("inside a gate's slot = %+v", s)
	}
	t.Setenv(GateSlotDirEnv, "")
	got, err := GateSlotDir()
	if err != nil {
		t.Skipf("no user cache directory: %v", err)
	}
	cache, _ := os.UserCacheDir()
	if got != filepath.Join(cache, "kalfa", "gate-slots") {
		t.Fatalf("default dir = %q", got)
	}
}
