package gates

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/process"
)

const (
	// machineSlotDirEnv is the slot directory the "machinegate" helpers share.
	machineSlotDirEnv = "KALFA_GATES_TEST_SLOTDIR"
	// machineMarkerEnv is the marker file the exclusive gates create.
	machineMarkerEnv = "KALFA_GATES_TEST_MARKER"
	// machineRounds is how many heavy gates each helper runs.
	machineRounds = 5
)

// runMachineGates is the "machinegate" helper: a stand-in for one Kalfa
// process at parallel 1 that runs machineRounds heavy gates, each taking the
// one machine-wide slot of the shared directory. It exits 1 when any gate
// failed, which is what an overlap makes the exclusive gate do.
func runMachineGates() int {
	lane := Lane{
		Parallel: 1,
		Machine:  &process.MachineGateSlots{Dir: os.Getenv(machineSlotDirEnv), N: 1, Retry: 20 * time.Millisecond},
		Holder:   process.GateSlotHolder{PID: os.Getpid(), Repo: "repo-" + strconv.Itoa(os.Getpid())},
	}
	g := config.Gate{
		Name: "suite", Run: bin() + ` exclusive "` + os.Getenv(machineMarkerEnv) + `"`,
		Required: true, TimeoutMs: 60_000, MaxOutputChars: 6000,
	}
	failed := 0
	for range machineRounds {
		res := RunGateIn(context.Background(), g, ".", nil, lane)
		if !res.Ok {
			fmt.Fprintln(os.Stderr, res.Output)
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}

// exclusiveGate is the gate the helpers run: it creates marker with
// O_EXCL, so it fails when another helper's gate is running at the same
// time, works for a while, and removes it. It also fails when its
// environment does not say it holds a machine-wide slot.
func exclusiveGate(marker string) int {
	if os.Getenv(process.InGateSlotEnv) == "" {
		fmt.Println("no " + process.InGateSlotEnv + " in the gate's environment")
		return 4
	}
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Println("overlap: " + err.Error())
		return 3
	}
	_ = f.Close()
	time.Sleep(150 * time.Millisecond)
	if err := os.Remove(marker); err != nil {
		fmt.Println(err)
		return 5
	}
	return 0
}

// ADR 0331: two separate OS processes contending for one machine-wide slot
// never run their heavy gates at the same time. Each gate fails if it finds
// the other's marker file, so one overlap fails a helper.
func TestMachineGateSlotKeepsTwoProcessesGatesApart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "running")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	outs := make([][]byte, 2)
	for i := range 2 {
		cmd := newHelperCmd("machinegate")
		cmd.Env = append(cmd.Env, machineSlotDirEnv+"="+dir, machineMarkerEnv+"="+marker, process.InGateSlotEnv+"=")
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], errs[i] = cmd.CombinedOutput()
		}()
	}
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("helper %d: %v\n%s", i, errs[i], outs[i])
		}
	}
}

// ADR 0331: a heavy gate at parallel 1 takes the machine-wide slot, waits
// while another holds it, naming that holder, and a light gate takes none.
func TestLaneTakesAMachineSlotAtParallelOne(t *testing.T) {
	t.Parallel()
	slots := &process.MachineGateSlots{Dir: t.TempDir(), N: 1, Retry: 10 * time.Millisecond}
	other, err := slots.TryAcquire(process.GateSlotHolder{PID: 7, Repo: "other-repo", Gate: "suite"})
	if other == nil || err != nil {
		t.Fatalf("pre-hold: %v, %v", other, err)
	}
	var waitedFor []process.GateSlotHolder
	var acquired []bool
	lane := Lane{
		Parallel: 1,
		Machine:  slots,
		OnMachineWait: func(_ config.Gate, holders []process.GateSlotHolder, _ int) {
			waitedFor = holders
			time.AfterFunc(100*time.Millisecond, other.Release)
		},
		OnMachineAcquired: func(_ config.Gate, _ time.Duration, ok bool) { acquired = append(acquired, ok) },
	}
	light := gate(func(g *config.Gate) { f := false; g.Heavy = &f })
	if res := RunGateIn(context.Background(), light, ".", nil, lane); !res.Ok || waitedFor != nil {
		t.Fatalf("light gate: %+v, waited for %v", res, waitedFor)
	}
	if res := RunGateIn(context.Background(), gate(nil), ".", nil, lane); !res.Ok {
		t.Fatalf("heavy gate: %+v", res)
	}
	if len(waitedFor) != 1 || waitedFor[0].Repo != "other-repo" || waitedFor[0].Gate != "suite" {
		t.Fatalf("waited for %+v", waitedFor)
	}
	if len(acquired) != 1 || !acquired[0] {
		t.Fatalf("acquired = %v", acquired)
	}
	// Released when the gate ended.
	if s, _ := slots.TryAcquire(process.GateSlotHolder{}); s == nil {
		t.Fatal("the gate kept its slot")
	} else {
		s.Release()
	}

	// A wait ended by ctx gives up without running the gate.
	held, _ := slots.TryAcquire(process.GateSlotHolder{})
	defer held.Release()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	res := RunGateIn(ctx, gate(nil), ".", nil, Lane{Parallel: 1, Machine: slots})
	if res.Ok || res.ExitCode != -1 {
		t.Fatalf("aborted gate: %+v", res)
	}
}
