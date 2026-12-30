package gates

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
)

// helperEnv selects what the re-executed test binary does instead of
// running the tests (the standard helper-process pattern). Gate commands
// inherit it from the test process, so a test sets it with t.Setenv before
// running a gate that names the test binary.
const helperEnv = "KALFA_GATES_TEST_HELPER"

// testBinary is os.Args[0] made absolute, so a helper started in another
// working directory still finds it.
var testBinary string

const (
	// taskkillWaitEnv, in the test process's environment, makes the
	// taskkill stand-in wait for the pid file pidFileEnv names before
	// exiting 1.
	taskkillWaitEnv = "KALFA_GATES_TEST_TASKKILL_WAIT"
	// pidFileEnv names the file the "pidfile" helper writes its pid to.
	pidFileEnv = "KALFA_GATES_TEST_PIDFILE"
)

// bin is the test binary quoted, so cmd.exe and sh both accept it in a gate
// command.
func bin() string { return `"` + testBinary + `"` }

func TestMain(m *testing.M) {
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	mode := os.Getenv(helperEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	// Started by KillTree as `<TaskkillCommand> /PID <pid> /T /F`: it
	// inherits whatever helper mode the gate had, and stands in for a
	// taskkill that exits nonzero without touching the tree.
	if len(os.Args) > 1 && os.Args[1] == "/PID" {
		// With taskkillWaitEnv set it waits until the shell it fails to kill
		// has created its child, which writes the pid file, before exiting.
		if os.Getenv(taskkillWaitEnv) != "" {
			for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
				if _, err := os.Stat(os.Getenv(pidFileEnv)); err == nil {
					break
				}
			}
		}
		os.Exit(1)
	}
	os.Exit(runHelper(mode))
}

func runHelper(mode string) int {
	switch mode {
	case "hang":
		// node -e "console.log(process.pid);setTimeout(()=>{},30000)"
		fmt.Println(os.Getpid())
		time.Sleep(30 * time.Second)
		return 0
	case "survivor":
		// node -e "console.log(process.pid);setTimeout(()=>{},60000)"
		fmt.Println(os.Getpid())
		time.Sleep(60 * time.Second)
		return 0
	case "split":
		// The bytes of a euro sign in two writes with a pause between.
		euro := []byte("€")
		_, _ = os.Stdout.Write(append([]byte("a"), euro[:1]...))
		time.Sleep(300 * time.Millisecond)
		_, _ = os.Stdout.Write(append(append([]byte(nil), euro[1:]...), 'z'))
		return 0
	case "env":
		fmt.Printf("CI=%s NO_COLOR=%s FORCE_COLOR=%s\n", os.Getenv("CI"), os.Getenv("NO_COLOR"), os.Getenv("FORCE_COLOR"))
		return 0
	case "streams":
		fmt.Fprint(os.Stdout, "out")
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(os.Stderr, "err")
		return 0
	case "background":
		// Start a survivor with none of this process's stdio, print its pid,
		// and exit 0: a gate that leaves a background command running.
		child := newHelperCmd("survivor")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Println(child.Process.Pid)
		return 0
	case "pidfile":
		// Write this process's pid to the file pidFileEnv names, then hang.
		if err := os.WriteFile(os.Getenv(pidFileEnv), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
			return 2
		}
		time.Sleep(60 * time.Second)
		return 0
	case "handoff":
		// Hand the pipes to a grandchild and exit 0.
		child := newHelperCmd("late", strconv.Itoa(os.Getpid()))
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	case "late":
		// Wait for the parent to be gone, then print `late` 300ms later.
		parent, err := strconv.Atoi(os.Args[1])
		if err != nil {
			return 2
		}
		fmt.Println(os.Getpid())
		for alive(parent) {
			time.Sleep(25 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		fmt.Println("late")
		time.Sleep(60 * time.Second)
		return 0
	case "machinegate":
		// A Kalfa stand-in running heavy gates under a machine-wide slot, or,
		// with the argument exclusive, one of those gates (ADR 0331).
		if len(os.Args) > 2 && os.Args[1] == "exclusive" {
			return exclusiveGate(os.Args[2])
		}
		return runMachineGates()
	case "rungate":
		// The calling process of "releases the pipes": run the real RunGate
		// and exit once it returns.
		run := bin()
		if runtime.GOOS == "windows" {
			// No taskkill: only the shell is killed at the timeout and its
			// grandchild keeps the pipes (ADR 0020).
			setTaskkill(filepath.Join(os.TempDir(), "kalfa-no-such-taskkill.exe"))
		} else {
			run += " &"
		}
		if err := os.Setenv(helperEnv, "survivor"); err != nil {
			return 2
		}
		g := config.Gate{Name: "s", Run: run, TimeoutMs: 1500, Required: true, MaxOutputChars: 4000}
		r := RunGate(context.Background(), g, ".", nil)
		data, err := json.Marshal(r)
		if err != nil {
			return 2
		}
		fmt.Println(string(data))
		return 0
	case "interval":
		return intervalHelper(os.Args[1:])
	case "laneenv":
		fmt.Printf("KALFA_LANES=%s GOMAXPROCS=%s GOFLAGS=%s VITEST_MAX_WORKERS=%s\n", os.Getenv("KALFA_LANES"),
			os.Getenv("GOMAXPROCS"), os.Getenv("GOFLAGS"), os.Getenv("VITEST_MAX_WORKERS"))
		return 0
	case "write":
		return writeOutputs(os.Args[1:])
	case "serve":
		return serveHelper(os.Args[1:])
	case "zombieharness":
		return zombieHarness()
	case "subreaper":
		return subreaper()
	}
	return 2
}

// writeOutputs is the "write" helper. Each argument is a file to write, as
// path or path=bytes, or one of say=<text>, exit=<code>, and hang.
func writeOutputs(args []string) int {
	for _, arg := range args {
		name, value, sized := strings.Cut(arg, "=")
		switch {
		case name == "say":
			fmt.Println(value)
			continue
		case name == "exit":
			code, err := strconv.Atoi(value)
			if err != nil {
				return 2
			}
			return code
		case name == "hang":
			time.Sleep(60 * time.Second)
			return 0
		}
		size := 3
		if sized {
			n, err := strconv.Atoi(value)
			if err != nil {
				return 2
			}
			size = n
		}
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := os.WriteFile(name, make([]byte, size), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	return 0
}

// newHelperCmd starts the test binary in helper mode with args.
func newHelperCmd(mode string, args ...string) *exec.Cmd {
	cmd := exec.Command(testBinary, args...)
	cmd.Env = append(os.Environ(), helperEnv+"="+mode)
	return cmd
}

// gate is GateSchema.parse({name: 'g', run: 'echo hi', ...over}): the
// schema's defaults, then the overrides.
func gate(over func(g *config.Gate)) config.Gate {
	g := config.Gate{Name: "g", Run: "echo hi", Required: true, TimeoutMs: 10 * 60 * 1000, MaxOutputChars: 6000}
	if over != nil {
		over(&g)
	}
	return g
}

// tempDir is os.MkdirTemp with best-effort removal: a killed grandchild can
// still hold the directory on Windows, so t.TempDir's strict cleanup is not
// used.
func tempDir(t *testing.T, pattern string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", pattern)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// cwd is process.cwd().
func cwd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

var (
	pidLine       = regexp.MustCompile(`(?m)^(\d+)\s*$`)
	pidRecord     = regexp.MustCompile(`(?m)^(\d+)\r?\n`)
	lateRecord    = regexp.MustCompile(`(?m)^late\r?\n`)
	replacementCh = "�"
)

// pidIn is the first line of output that is only a number.
func pidIn(output string) (int, bool) {
	m := pidLine.FindStringSubmatch(output)
	if m == nil {
		return 0, false
	}
	pid, err := strconv.Atoi(m[1])
	return pid, err == nil
}

// settleDeath waits up to five seconds for pid to stop running.
func settleDeath(pid int) bool {
	for i := 0; i < 50 && alive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return !alive(pid)
}

// killPid kills pid if it is still running.
func killPid(pid int) {
	if pid <= 0 || !alive(pid) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		// Already gone: nothing to do.
		_ = p.Kill()
		_ = p.Release()
	}
}

// withTaskkill points process.TaskkillCommand (Windows only) at command for
// the rest of the test.
func withTaskkill(t *testing.T, command string) {
	t.Helper()
	restore := setTaskkill(command)
	t.Cleanup(restore)
}

// drainStdin blocks until stdin ends.
func drainStdin() { _, _ = io.Copy(io.Discard, os.Stdin) }

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
