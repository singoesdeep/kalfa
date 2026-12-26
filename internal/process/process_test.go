package process

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// helperEnv selects what the re-executed test binary does instead of
// running the tests (the standard helper-process pattern).
const helperEnv = "KALFA_PROCESS_TEST_HELPER"

// helperLife bounds every helper process, so a failed kill cannot leave one
// running for long.
const helperLife = 60 * time.Second

// testBinary is os.Args[0] made absolute, so a helper started in another
// working directory still finds it.
var testBinary string

func TestMain(m *testing.M) {
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "parent":
		// Start a grandchild that shares this process's stdout, report its
		// pid, then wait to be killed.
		child := exec.Command(testBinary)
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Printf("ready %d\n", child.Process.Pid)
		time.Sleep(helperLife)
		os.Exit(0)
	case "background":
		// Start a grandchild with no stdio of ours, report its pid, and exit
		// 0 at once: a builder's background command after a normal end.
		child := exec.Command(testBinary)
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Printf("ready %d\n", child.Process.Pid)
		os.Exit(0)
	case "sleep":
		time.Sleep(helperLife)
		os.Exit(0)
	case "gateslot":
		// Hold a machine-wide gate slot in the directory gateSlotDirTestEnv
		// names, report it, then wait to be killed (ADR 0331).
		os.Exit(holdGateSlot())
	case "allocate":
		// Touch every page, or the memory is never resident.
		data := make([]byte, 64<<20)
		for i := 0; i < len(data); i += 4096 {
			data[i] = 1
		}
		runtime.KeepAlive(data)
		os.Exit(0)
	case "exit3":
		fmt.Fprint(os.Stderr, "  bad option \n\n")
		os.Exit(3)
	default:
		os.Exit(2)
	}
}

func helperEnviron(mode string) []string {
	return append(os.Environ(), helperEnv+"="+mode)
}

// tempDir is os.MkdirTemp with best-effort removal: a grandchild can hold
// the directory open on Windows, so t.TempDir's strict cleanup is not used.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "kalfa-process-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestDescendantsOf(t *testing.T) {
	// tests/stop.test.ts:429
	t.Run("finds every descendant from a ps table and ignores unrelated processes", func(t *testing.T) {
		table := ParseProcessTable(strings.Join([]string{
			"    1     0", "  100     1", "  101   100", "  102   101", "  103   100", "  200     1", "  201   200", "garbage", "",
		}, "\n"))
		if !slices.Contains(table, [2]int{102, 101}) {
			t.Fatalf("table %v does not contain [102 101]", table)
		}
		got := DescendantsOf(100, table)
		sorted := slices.Clone(got)
		slices.Sort(sorted)
		if !reflect.DeepEqual(sorted, []int{101, 102, 103}) {
			t.Fatalf("sorted descendants = %v", sorted)
		}
		// The TypeScript's own order, breadth first and in table order.
		if !reflect.DeepEqual(got, []int{101, 103, 102}) {
			t.Fatalf("descendants = %v, want [101 103 102]", got)
		}
		if got := DescendantsOf(999, table); len(got) != 0 {
			t.Fatalf("DescendantsOf(999) = %v, want []", got)
		}
	})

	t.Run("a self-parented row and a cycle do not loop", func(t *testing.T) {
		got := DescendantsOf(1, [][2]int{{1, 1}, {2, 1}, {3, 2}, {1, 3}})
		if !reflect.DeepEqual(got, []int{2, 3}) {
			t.Fatalf("got %v", got)
		}
	})
}

func TestParseProcessTable(t *testing.T) {
	nbsp := string(rune(0xA0))
	// Expected output pinned with node: the TypeScript parseProcessTable over
	// the same lines gives
	// [[16,1],[100,5],[100,-5],[100,1],[2,1],[5,1],[6,1],[7,1],[10,3],[11,7],[12,0],[14,1]].
	lines := []string{
		"", "   ", "garbage", "0 1", "-3 1", "0x10 1", "1e2 5", "100 -5", "100", "100 1 extra",
		"1.5 1", "2.0 1", "  5  1\r", nbsp + "6" + nbsp + "1", "Infinity 1", "+7 1", "1_0 1", "8 0x", "9 .",
		"10 0b11", "11 0o7", "12 -0", "13 1e400", "14\t1", "-0x5 1", "15 abc",
	}
	want := [][2]int{{16, 1}, {100, 5}, {100, -5}, {100, 1}, {2, 1}, {5, 1}, {6, 1}, {7, 1}, {10, 3}, {11, 7}, {12, 0}, {14, 1}}
	if got := ParseProcessTable(strings.Join(lines, "\n")); !reflect.DeepEqual(got, want) {
		t.Fatalf("\n got: %v\nwant: %v", got, want)
	}
	if got := ParseProcessTable(""); len(got) != 0 {
		t.Fatalf("empty table = %v", got)
	}
}

func TestListProcesses(t *testing.T) {
	t.Run("a failing ps is reported with its status and trimmed stderr", func(t *testing.T) {
		old := psCommand
		psCommand = testBinary
		t.Cleanup(func() { psCommand = old })
		t.Setenv(helperEnv, "exit3")
		_, err := ListProcesses()
		if err == nil || err.Error() != "ps exited with status 3: bad option" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a missing ps is an error", func(t *testing.T) {
		old := psCommand
		psCommand = "kalfa-no-such-ps-command"
		t.Cleanup(func() { psCommand = old })
		if _, err := ListProcesses(); err == nil {
			t.Fatal("no error")
		}
	})

	t.Run("lists this process under its parent", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no ps; KillTree never lists processes there")
		}
		text, err := ListProcesses()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(ParseProcessTable(text), [2]int{os.Getpid(), os.Getppid()}) {
			t.Fatalf("pid %d under %d not in:\n%s", os.Getpid(), os.Getppid(), text)
		}
	})
}

func TestShellCommand(t *testing.T) {
	t.Run("runs an echo and returns its output", func(t *testing.T) {
		cmd := ShellCommand("echo hello")
		cmd.Dir = tempDir(t)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimRight(string(out), "\r\n"); got != "hello" {
			t.Fatalf("output %q", out)
		}
	})

	t.Run("passes the exit status through", func(t *testing.T) {
		cmd := ShellCommand("exit 7")
		err := cmd.Run()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 7 {
			t.Fatalf("err = %v", err)
		}
	})
}

// signalWriter collects output and signals once a complete "ready <pid>"
// line has arrived.
type signalWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	ready chan int
	sent  bool
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if !w.sent {
		s := w.buf.String()
		if i := strings.Index(s, "ready "); i >= 0 {
			rest := s[i+len("ready "):]
			if j := strings.IndexByte(rest, 0x0A); j >= 0 {
				if pid, err := strconv.Atoi(strings.TrimSpace(rest[:j])); err == nil {
					w.sent = true
					w.ready <- pid
				}
			}
		}
	}
	return len(p), nil
}

func TestKillTree(t *testing.T) {
	t.Run("a killed child whose grandchild holds its stdout still lets Wait return", func(t *testing.T) {
		// The child runs through the shell, as gates do, so the tree is
		// shell -> helper -> grandchild, and the grandchild inherits the
		// stdout pipe Wait copies from.
		cmd := ShellCommand(`"` + testBinary + `"`)
		cmd.Env = helperEnviron("parent")
		cmd.Dir = tempDir(t)
		out := &signalWriter{ready: make(chan int, 1)}
		cmd.Stdout = out // not an *os.File, so Wait waits for the pipe to close
		cmd.WaitDelay = StdioDrain
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var grandchild int
		select {
		case grandchild = <-out.ready:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("helper never reported its grandchild")
		}
		t.Cleanup(func() {
			if p, err := os.FindProcess(grandchild); err == nil {
				_ = p.Kill()
				_ = p.Release()
			}
		})

		KillTree(cmd.Process, KillTreeOptions{Descendants: true, Fallback: true})
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			// A killed child is an ExitError (or ErrWaitDelay if a pipe was
			// still held); either way Wait returned.
			if err == nil {
				t.Fatal("Wait reported success for a killed child")
			}
		case <-time.After(15 * time.Second):
			t.Fatal("Wait did not return within 15 seconds")
		}
		if !processGone(grandchild, 10*time.Second) {
			t.Fatalf("grandchild %d survived KillTree", grandchild)
		}
	})

	t.Run("a nil process is ignored", func(t *testing.T) {
		KillTree(nil, KillTreeOptions{Descendants: true, Fallback: true})
	})
}

func TestGroup(t *testing.T) {
	// The tree is shell -> helper -> grandchild, as for a gate; the helper
	// exits 0 and leaves the grandchild running.
	startBackground := func(t *testing.T) (*exec.Cmd, *Group, int) {
		t.Helper()
		cmd := ShellCommand(`"` + testBinary + `"`)
		cmd.Env = helperEnviron("background")
		cmd.Dir = tempDir(t)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.WaitDelay = StdioDrain
		g, err := Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("Wait: %v\n%s", err, out.String())
		}
		var grandchild int
		if _, err := fmt.Sscanf(out.String(), "ready %d", &grandchild); err != nil {
			t.Fatalf("no grandchild pid in %q", out.String())
		}
		t.Cleanup(func() {
			if p, err := os.FindProcess(grandchild); err == nil {
				_ = p.Kill()
				_ = p.Release()
			}
		})
		return cmd, g, grandchild
	}

	t.Run("Kill after a normal exit ends the background grandchild", func(t *testing.T) {
		_, g, grandchild := startBackground(t)
		if processGone(grandchild, 500*time.Millisecond) {
			t.Fatalf("grandchild %d was gone before Kill: the test proves nothing", grandchild)
		}
		g.Kill()
		if !processGone(grandchild, 10*time.Second) {
			t.Fatalf("grandchild %d survived Group.Kill", grandchild)
		}
		// Idempotent.
		g.Kill()
	})

	t.Run("Start keeps the SysProcAttr the command already has", func(t *testing.T) {
		cmd := ShellCommand("exit 0")
		attr := cmd.SysProcAttr
		g, err := Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		g.Kill()
		if runtime.GOOS == "windows" && cmd.SysProcAttr != attr {
			t.Fatal("SysProcAttr was replaced")
		}
	})

	t.Run("a failed start returns the error and no group", func(t *testing.T) {
		g, err := Start(exec.Command(filepath.Join(tempDir(t), "kalfa-no-such-binary")))
		if err == nil || g != nil {
			t.Fatalf("Start = %v, %v; want nil and an error", g, err)
		}
	})

	t.Run("Kill on a nil group is a no-op", func(t *testing.T) {
		var g *Group
		g.Kill()
	})
}

func TestPeakMemory(t *testing.T) {
	t.Run("counts what a command under the shell used, until Kill", func(t *testing.T) {
		switch runtime.GOOS {
		case "windows", "linux", "darwin":
		default:
			t.Skipf("peak memory is unknown on %s", runtime.GOOS)
		}
		cmd := ShellCommand(`"` + testBinary + `"`)
		cmd.Env = helperEnviron("allocate")
		g, err := Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		defer g.Kill()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		peak, ok := g.PeakMemory()
		if !ok || peak < 48<<20 || peak >= 4<<30 {
			t.Fatalf("PeakMemory = %d, %v; want 48 MiB to 4 GiB", peak, ok)
		}
		g.Kill()
		if peak, ok := g.PeakMemory(); ok || peak != 0 {
			t.Fatalf("after Kill: PeakMemory = %d, %v", peak, ok)
		}
	})

	t.Run("is unknown for a nil group", func(t *testing.T) {
		var g *Group
		if peak, ok := g.PeakMemory(); ok || peak != 0 {
			t.Fatalf("PeakMemory = %d, %v", peak, ok)
		}
	})
}
