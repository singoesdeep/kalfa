package gates

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// prSetChildSubreaper is PR_SET_CHILD_SUBREAPER.
const prSetChildSubreaper = 36

// zombieHarness runs RunGate and aborts it once the hanging helper has
// printed its pid; KillTree SIGKILLs that helper, then the shell, which has
// exec'd into sleep and never reaps. It prints the result, then stays alive
// until stdin ends.
func zombieHarness() int {
	g := config.Gate{
		Name:           "z",
		Run:            helperEnv + "=hang " + bin() + " & exec sleep 30",
		TimeoutMs:      30000,
		Required:       true,
		MaxOutputChars: 4000,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := ""
	r := RunGate(ctx, g, ".", &GateObserver{OnOutput: func(_ config.Gate, _, chunk string) {
		seen += chunk
		if _, ok := pidIn(seen); ok {
			cancel()
		}
	}})
	data, err := json.Marshal(r)
	if err != nil {
		return 2
	}
	fmt.Println(string(data))
	// Stay alive, and so keep the zombie unreaped, until the test says so.
	drainStdin()
	return 0
}

// subreaper makes itself the child subreaper and the harness's parent, so
// the killed helper is parked on it, which waits only for the harness and
// leaves it a zombie meanwhile. Once the harness exits it reaps every
// adopted descendant itself, as a container's non-reaping PID 1 would not
// (review finding 20261203-134720:F1.9:1).
func subreaper() int {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		return 97
	}
	harness := newHelperCmd("zombieharness")
	harness.Stdin = os.Stdin
	harness.Stdout = os.Stdout
	harness.Stderr = os.Stderr
	if err := harness.Start(); err != nil {
		return 2
	}
	_ = harness.Wait()
	for {
		var ws syscall.WaitStatus
		if _, err := syscall.Wait4(-1, &ws, 0, nil); errors.Is(err, syscall.ECHILD) {
			break
		} else if err != nil && !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	return harness.ProcessState.ExitCode()
}

// runZombieCase is review finding 20261203-124337:R1:5 on the real
// tree-kill path: alive, the assertion the tree-kill tests make, must count
// the killed, unreaped descendant as dead.
func runZombieCase(t *testing.T) {
	harness := newHelperCmd("subreaper")
	stdin, err := harness.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := harness.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	out := ""
	harness.Stderr = writerFunc(func(p []byte) {
		mu.Lock()
		out += string(p)
		mu.Unlock()
	})
	if err := harness.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	exited := make(chan struct{})
	pid := 0
	defer func() {
		// Ending the harness lets the subreaper reap the zombie, then exit.
		_ = stdin.Close()
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			_ = harness.Process.Kill()
			<-exited
		}
		code := harness.ProcessState.ExitCode()
		mu.Lock()
		defer mu.Unlock()
		// After the cleanup, so a failure above is not masked by one here.
		if code != 0 {
			t.Errorf("harness exit code = %d, want 0\n%s", code, out)
		}
		// Reaped by the test's own subreaper, not left to PID 1.
		if pid != 0 {
			if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err == nil {
				t.Errorf("/proc/%d still exists", pid)
			}
		}
	}()

	var result *types.GateResult
	deadline := time.After(30 * time.Second)
wait:
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				break wait
			}
			mu.Lock()
			out += line + "\n"
			mu.Unlock()
			if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
				var r types.GateResult
				if err := json.Unmarshal([]byte(line), &r); err == nil {
					result = &r
				}
				break wait
			}
		case <-deadline:
			break wait
		}
	}
	go func() {
		// Drain whatever else the harness writes, then reap it.
		for range lines {
		}
		_ = harness.Wait()
		close(exited)
	}()
	if result == nil {
		mu.Lock()
		sofar := out
		mu.Unlock()
		t.Fatalf("no result\n%s", sofar)
	}
	if result.Ok {
		t.Error("ok = true, want false")
	}
	p, ok := pidIn(result.Output)
	if !ok {
		t.Fatalf("no pid in output %q", result.Output)
	}
	pid = p

	// The fixture holds: killed, a zombie, parked on the subreaper, and still
	// reachable by signal 0, which is what fooled the old check.
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	stat := string(data)
	fields := strings.Split(stat[strings.LastIndex(stat, ")")+2:], " ")
	if fields[0] != "Z" {
		t.Errorf("state = %q, want Z", fields[0])
	}
	if fields[1] != strconv.Itoa(harness.Process.Pid) {
		t.Errorf("ppid = %s, want %d", fields[1], harness.Process.Pid)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Errorf("kill(%d, 0) = %v, want nil", pid, err)
	}

	// The tree-kill tests' descendant-death assertion.
	if !settleDeath(pid) {
		t.Error("settleDeath = false, want true")
	}
}

type writerFunc func(p []byte)

func (f writerFunc) Write(p []byte) (int, error) {
	f(p)
	return len(p), nil
}
