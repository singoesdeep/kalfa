package process

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
)

// processGone reports whether pid has exited within d. A process that can
// no longer be opened is gone; one that can is waited for.
func processGone(pid int, d time.Duration) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	defer p.Release()
	done := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// startSleeper starts a helper that sleeps, with no stdio.
func startSleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(testBinary)
	cmd.Env = helperEnviron("sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd
}

// waitFor reports whether cmd exits within d.
func waitFor(cmd *exec.Cmd, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// withTaskkill points TaskkillCommand at command for the rest of the test.
func withTaskkill(t *testing.T, command string) {
	t.Helper()
	old := TaskkillCommand
	TaskkillCommand = command
	t.Cleanup(func() { TaskkillCommand = old })
}

func TestKillTreeWindowsFallback(t *testing.T) {
	// The sleeper's own environment selects "sleep"; a taskkill stand-in
	// started by KillTree inherits this process's environment instead.
	cases := []struct {
		name     string
		taskkill string
		env      string
		fallback bool
		killed   bool
	}{
		{"a taskkill that cannot start kills the child with fallback", "kalfa-no-such-taskkill", "", true, true},
		{"a taskkill that cannot start leaves the child without fallback", "kalfa-no-such-taskkill", "", false, false},
		{"a taskkill that exits nonzero kills the child with fallback", testBinary, "exit3", true, true},
		{"a taskkill that exits nonzero leaves the child without fallback", testBinary, "exit3", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withTaskkill(t, c.taskkill)
			if c.env != "" {
				// The stand-in must be startable, or this case would only
				// repeat the cannot-start one.
				if _, err := exec.LookPath(c.taskkill); err != nil {
					t.Fatal(err)
				}
				t.Setenv(helperEnv, c.env)
			}
			cmd := startSleeper(t)
			KillTree(cmd.Process, KillTreeOptions{Fallback: c.fallback})
			wait := 15 * time.Second
			if !c.killed {
				// Long enough for the stand-in to start and exit 3.
				wait = 3 * time.Second
			}
			if got := waitFor(cmd, wait); got != c.killed {
				t.Fatalf("child exited = %v, want %v", got, c.killed)
			}
		})
	}

	t.Run("the real taskkill ends a child without fallback", func(t *testing.T) {
		cmd := startSleeper(t)
		KillTree(cmd.Process, KillTreeOptions{})
		if !waitFor(cmd, 15*time.Second) {
			t.Fatal("child survived taskkill")
		}
	})
}

func TestShellCommandWindowsCommandLine(t *testing.T) {
	t.Run("ComSpec with the command quoted verbatim", func(t *testing.T) {
		t.Setenv("ComSpec", `C:\Windows\System32\cmd.exe`)
		cmd := ShellCommand(`"a b" & echo "c"`)
		want := `C:\Windows\System32\cmd.exe /d /s /c ""a b" & echo "c""`
		if got := cmd.SysProcAttr.CmdLine; got != want {
			t.Fatalf("\n got: %s\nwant: %s", got, want)
		}
		if !strings.EqualFold(cmd.Path, `C:\Windows\System32\cmd.exe`) {
			t.Fatalf("Path = %s", cmd.Path)
		}
	})

	t.Run("cmd.exe when ComSpec is empty", func(t *testing.T) {
		t.Setenv("ComSpec", "")
		cmd := ShellCommand("echo x")
		if got, want := cmd.SysProcAttr.CmdLine, `cmd.exe /d /s /c "echo x"`; got != want {
			t.Fatalf("\n got: %s\nwant: %s", got, want)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimRight(string(out), "\r\n") != "x" {
			t.Fatalf("output %q", out)
		}
	})
}

// The hand-written JOBOBJECT_EXTENDED_LIMIT_INFORMATION and THREADENTRY32
// must have the sizes the kernel expects, or SetInformationJobObject and
// Thread32First fail.
func TestWindowsStructSizes(t *testing.T) {
	want := map[string]uintptr{"amd64": 144, "arm64": 144, "386": 112, "arm": 112}[runtime.GOARCH]
	if want == 0 {
		t.Skipf("no known size for %s", runtime.GOARCH)
	}
	if got := unsafe.Sizeof(jobObjectExtendedLimit{}); got != want {
		t.Errorf("JOBOBJECT_EXTENDED_LIMIT_INFORMATION size = %d, want %d", got, want)
	}
	if got := unsafe.Sizeof(threadEntry32{}); got != 28 {
		t.Errorf("THREADENTRY32 size = %d, want 28", got)
	}
}

// Without a job object (JobObjects false stands in for one that cannot be
// created) the command still runs and Group.Kill leaves its tree alone:
// the fallback is the old behaviour, not a failure.
func TestGroupWithoutAJobObject(t *testing.T) {
	JobObjects = false
	t.Cleanup(func() { JobObjects = true })
	cmd := exec.Command(testBinary)
	cmd.Env = helperEnviron("sleep")
	g, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	g.Kill()
	if waitFor(cmd, 500*time.Millisecond) {
		t.Fatal("Kill ended a command that runs in no job")
	}
}

func TestPeakMemoryWithoutAJobObject(t *testing.T) {
	JobObjects = false
	t.Cleanup(func() { JobObjects = true })
	cmd := exec.Command(testBinary)
	cmd.Env = helperEnviron("allocate")
	g, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Kill()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if peak, ok := g.PeakMemory(); ok || peak != 0 {
		t.Fatalf("PeakMemory = %d, %v", peak, ok)
	}
}
