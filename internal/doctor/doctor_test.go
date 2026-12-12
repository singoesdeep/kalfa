package doctor

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The probeCli test that needs a real CLI runs `node --version` in the
// TypeScript. The port puts this test binary on PATH as `node` and
// TestMain turns the re-executed binary into a CLI printing a version when
// fakeCLIEnv is set (as internal/runner/fakecli_test.go does).
const (
	fakeCLIEnv     = "KALFA_DOCTOR_FAKE_CLI"
	fakeCLIVersion = "v22.0.0-fake"
	// fakeCLIHang as fakeCLIEnv makes the fake hang instead of printing.
	fakeCLIHang = "hang"
	// fakeCLISignal as fakeCLIEnv makes the fake kill itself with SIGKILL
	// (POSIX only; see probe_signal_test.go).
	fakeCLISignal = "signal"
	// fakeReadyEnv names a file the fake creates as soon as it starts.
	fakeReadyEnv = "KALFA_DOCTOR_FAKE_READY"
	// fakeCLIBackground as fakeCLIEnv makes the fake start a background
	// child, print the child's pid as its version, and exit 0.
	fakeCLIBackground = "background"
	// fakeCLIBackgroundChild is the background child's mode: it sleeps.
	fakeCLIBackgroundChild = "background-child"
)

var testBinary string

func TestMain(m *testing.M) {
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	// As process.TaskkillCommand (`/PID <pid> /T /F`) it is a taskkill
	// that kills nothing.
	if len(os.Args) > 1 && os.Args[1] == "/PID" {
		os.Exit(0)
	}
	// Dispatched before m.Run, so the fake's --version never reaches the
	// testing flag parser.
	if os.Getenv(fakeCLIEnv) == "" {
		os.Exit(m.Run())
	}
	if ready := os.Getenv(fakeReadyEnv); ready != "" {
		_ = os.WriteFile(ready, nil, 0o644)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	switch os.Getenv(fakeCLIEnv) {
	case fakeCLIHang:
		// Hangs past any test's timeout; the probe has to kill it. On
		// Windows the probe runs the fake under cmd.exe, and a kill that lands
		// while cmd.exe is still creating the fake can miss it (taskkill /T
		// snapshots the tree first; docs/HANDOFF.md H3c). An orphaned fake
		// exits instead of holding its image for a minute, which failed the
		// test's TempDir cleanup under load.
		for end := time.Now().Add(time.Minute); time.Now().Before(end) && parentAlive(); {
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(1)
	case fakeCLISignal:
		killSelf()
	case fakeCLIBackground:
		// os.Args[0] is the bare "node" the probe ran; the image is found here.
		self, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(self)
		child.Env = append(os.Environ(), fakeCLIEnv+"="+fakeCLIBackgroundChild, fakeReadyEnv+"=")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_, _ = fmt.Fprintf(os.Stdout, "%d\n", child.Process.Pid)
		os.Exit(0)
	case fakeCLIBackgroundChild:
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	_, _ = os.Stdout.WriteString(fakeCLIVersion + "\n")
	os.Exit(0)
}

// installBinary puts the test binary at path: a hard link where the volume
// allows one, a copy otherwise.
func installBinary(t *testing.T, path string) {
	t.Helper()
	// Windows refuses to delete a hard link to an image that is running (the
	// test binary itself), so t.TempDir cleanup fails there with "Access is
	// denied"; a copy is a file of its own.
	if runtime.GOOS != "windows" {
		if err := os.Link(testBinary, path); err == nil {
			return
		}
	}
	data, err := os.ReadFile(testBinary)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestHeadToken(t *testing.T) {
	found := func(t *testing.T, command, want string) {
		t.Helper()
		got, ok := HeadToken(command)
		if !ok || got != want {
			t.Errorf("HeadToken(%q) = %q, %v; want %q, true", command, got, ok, want)
		}
	}
	missing := func(t *testing.T, command string) {
		t.Helper()
		if got, ok := HeadToken(command); ok {
			t.Errorf("HeadToken(%q) = %q, true; want not found", command, got)
		}
	}

	t.Run("extracts the first word of a simple command", func(t *testing.T) {
		found(t, "npm run typecheck", "npm")
	})
	t.Run("trims surrounding whitespace", func(t *testing.T) {
		found(t, "  pytest -q  ", "pytest")
	})
	t.Run("stops at a pipe", func(t *testing.T) {
		found(t, "tsc --noEmit | tee log", "tsc")
	})
	t.Run("returns undefined for an inline env assignment", func(t *testing.T) {
		missing(t, "CI=1 npm test")
	})
	t.Run("returns undefined for a quoted head token", func(t *testing.T) {
		missing(t, `"C:/Program Files/x/tsc.exe"`)
	})
	t.Run("returns undefined for the empty string", func(t *testing.T) {
		missing(t, "")
	})
	t.Run("returns undefined for a whitespace-only string", func(t *testing.T) {
		missing(t, "   ")
	})
	t.Run("does not choke on a $ in a later token", func(t *testing.T) {
		found(t, "echo $HOME", "echo")
	})
	t.Run("keeps a relative path token intact", func(t *testing.T) {
		found(t, "./scripts/check.sh", "./scripts/check.sh")
	})
}

func TestResolveExecutable(t *testing.T) {
	originalPath := os.Getenv("PATH")

	t.Run("resolves a relative path token to an existing file", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "tool.txt")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, ok := ResolveExecutable("./tool.txt", dir)
		if !ok || got != filepath.Join(dir, "tool.txt") {
			t.Errorf("got %q, %v; want %q", got, ok, filepath.Join(dir, "tool.txt"))
		}
	})

	t.Run("returns undefined when the path token points at a directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got, ok := ResolveExecutable("./subdir", dir); ok {
			t.Errorf("got %q, want not found", got)
		}
	})

	t.Run("returns undefined for an unknown token when PATH is empty", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PATH", "")
		if got, ok := ResolveExecutable("definitely-not-a-real-binary", dir); ok {
			t.Errorf("got %q, want not found", got)
		}
	})

	t.Run("finds a file placed in a directory prepended to PATH", func(t *testing.T) {
		dir := t.TempDir()
		var file string
		if runtime.GOOS == "windows" {
			file = filepath.Join(dir, "mytool.CMD")
			if err := os.WriteFile(file, []byte("@echo off"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else {
			file = filepath.Join(dir, "mytool")
			if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+originalPath)
		if got, ok := ResolveExecutable("mytool", dir); !ok || got != file {
			t.Errorf("got %q, %v; want %q", got, ok, file)
		}
	})

	t.Run("resolves a relative PATH entry against cwd and returns an absolute path", func(t *testing.T) {
		dir := t.TempDir()
		sub := filepath.Join(dir, "bin")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		var file string
		if runtime.GOOS == "windows" {
			file = filepath.Join(sub, "mytool.CMD")
			if err := os.WriteFile(file, []byte("@echo off"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else {
			file = filepath.Join(sub, "mytool")
			if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", "bin"+string(os.PathListSeparator)+originalPath)
		if got, ok := ResolveExecutable("mytool", dir); !ok || got != file {
			t.Errorf("got %q, %v; want %q", got, ok, file)
		}
	})
}

// The expected values are node's path.win32.resolve(cwd, p), run on Node
// 26. A drive-relative path on a drive other than cwd's resolves against
// that drive's current directory, which depends on the process, so it is
// not in the table.
func TestResolveMatchesNodeOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("path.win32 forms")
	}
	for _, tc := range []struct{ cwd, p, want string }{
		// Rooted without a drive.
		{`C:\repo`, `\tools\lint.exe`, `C:\tools\lint.exe`},
		{`C:\repo`, `/tools/lint`, `C:\tools\lint`},
		{`c:\repo`, `\x`, `c:\x`},
		{`C:\repo`, `\`, `C:\`},
		// Drive-relative on cwd's drive.
		{`C:\repo`, `C:x`, `C:\repo\x`},
		{`C:\repo`, `c:x`, `c:\repo\x`},
		{`c:\repo`, `C:x`, `C:\repo\x`},
		{`C:\repo`, `C:`, `C:\repo`},
		// Absolute with a drive.
		{`C:\repo`, `c:\a\..\b`, `c:\b`},
		{`C:\repo`, `C:\`, `C:\`},
		// UNC.
		{`C:\repo`, `\\server\share`, `\\server\share\`},
		{`C:\repo`, `\\server\share\`, `\\server\share\`},
		{`C:\repo`, `//server/share`, `\\server\share\`},
		{`C:\repo`, `//server/share/x`, `\\server\share\x`},
		{`C:\repo`, `\\server\share\x\..\..`, `\\server\share\`},
		{`C:\repo`, `\\server\share\..`, `\\server\share\`},
		{`\\server\share\dir`, `\x`, `\\server\share\x`},
		{`\\server\share\dir`, `..\..\..`, `\\server\share\`},
		{`\\server\share\dir`, `x\y\`, `\\server\share\dir\x\y`},
		{`\\server\share\dir`, `c:\x`, `c:\x`},
		{`\\server\share`, `x`, `\\server\share\x`},
		{`\\server\share`, `.`, `\\server\share\`},
		{`\\server\share\`, ``, `\\server\share\`},
		// Device paths.
		{`C:\repo`, `\\?\C:\x`, `\\?\C:\x`},
		{`C:\repo`, `\\?\C:`, `\\?\C:`},
		{`C:\repo`, `\\.\pipe\x`, `\\.\pipe\x`},
		{`C:\repo`, `\\.\pipe`, `\\.\pipe`},
		// Relative.
		{`C:\repo`, `..`, `C:\`},
		{`C:\repo`, `..\..\..`, `C:\`},
		{`C:\repo`, `a/b/`, `C:\repo\a\b`},
	} {
		if got := resolve(tc.cwd, tc.p); got != tc.want {
			t.Errorf("resolve(%q, %q) = %q; want %q", tc.cwd, tc.p, got, tc.want)
		}
	}
}

func TestResolveExecutableWindowsPathForms(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("rooted and drive-relative paths without a volume are Windows forms")
	}
	originalPath := os.Getenv("PATH")

	writeTool := func(t *testing.T, dir string) string {
		t.Helper()
		file := filepath.Join(dir, "tool.exe")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}

	t.Run("resolves a rooted path token without a volume on cwd's volume", func(t *testing.T) {
		file := writeTool(t, t.TempDir())
		otherDir := t.TempDir()
		rooted := file[len(filepath.VolumeName(file)):]
		got, ok := ResolveExecutable(rooted, otherDir)
		if !ok || got != file {
			t.Errorf("ResolveExecutable(%q, %q) = %q, %v; want %q", rooted, otherDir, got, ok, file)
		}
	})

	t.Run("resolves a forward-slash rooted path token on cwd's volume", func(t *testing.T) {
		file := writeTool(t, t.TempDir())
		otherDir := t.TempDir()
		rooted := filepath.ToSlash(file[len(filepath.VolumeName(file)):])
		got, ok := ResolveExecutable(rooted, otherDir)
		if !ok || got != file {
			t.Errorf("ResolveExecutable(%q, %q) = %q, %v; want %q", rooted, otherDir, got, ok, file)
		}
	})

	t.Run("resolves a drive-relative path token against cwd on the same drive", func(t *testing.T) {
		dir := t.TempDir()
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		file := writeTool(t, sub)
		token := filepath.VolumeName(dir) + `sub\tool.exe`
		got, ok := ResolveExecutable(token, dir)
		if !ok || got != file {
			t.Errorf("ResolveExecutable(%q, %q) = %q, %v; want %q", token, dir, got, ok, file)
		}
	})

	t.Run("keeps the token's spelling of the drive for a drive-relative path token", func(t *testing.T) {
		dir := t.TempDir()
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		file := writeTool(t, sub)
		vol := filepath.VolumeName(dir)
		other := strings.ToLower(vol)
		if other == vol {
			other = strings.ToUpper(vol)
		}
		token := other + `sub\tool.exe`
		want := other + file[len(vol):]
		got, ok := ResolveExecutable(token, dir)
		if !ok || got != want {
			t.Errorf("ResolveExecutable(%q, %q) = %q, %v; want %q", token, dir, got, ok, want)
		}
	})

	t.Run("resolves a rooted PATH entry without a volume on cwd's volume", func(t *testing.T) {
		binDir := t.TempDir()
		file := filepath.Join(binDir, "mytool.CMD")
		if err := os.WriteFile(file, []byte("@echo off"), 0o644); err != nil {
			t.Fatal(err)
		}
		otherDir := t.TempDir()
		rooted := binDir[len(filepath.VolumeName(binDir)):]
		t.Setenv("PATH", rooted+string(os.PathListSeparator)+originalPath)
		if got, ok := ResolveExecutable("mytool", otherDir); !ok || got != file {
			t.Errorf("got %q, %v; want %q", got, ok, file)
		}
	})
}

func TestProbeCli(t *testing.T) {
	t.Run("resolves with found: false for a nonexistent binary", func(t *testing.T) {
		result := ProbeCli(context.Background(), "kalfa-definitely-not-a-real-binary-xyz")
		if result != (ProbeResult{}) {
			t.Errorf("got %+v, want {found: false}", result)
		}
	})

	t.Run("resolves with found: true and a version string for node", func(t *testing.T) {
		// `node` is this test binary, first on PATH (see TestMain).
		dir := t.TempDir()
		name := "node"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		installBinary(t, filepath.Join(dir, name))
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv(fakeCLIEnv, "1")

		result := ProbeCli(context.Background(), "node")
		if !result.Found {
			t.Fatalf("got %+v, want found: true", result)
		}
		if result.Version == "" {
			t.Fatalf("got %+v, want a version", result)
		}
		if !strings.HasPrefix(result.Version, "v") {
			t.Errorf("version %q does not start with v", result.Version)
		}
		// And it is the fake's, not some other node's.
		if result.Version != fakeCLIVersion {
			t.Errorf("version %q, want the fake's %q", result.Version, fakeCLIVersion)
		}
	})

	t.Run("resolves with found: false instead of rejecting when spawn throws synchronously", func(t *testing.T) {
		// A NUL byte makes the spawn fail before any process starts.
		result := ProbeCli(context.Background(), "bad"+string(rune(0))+"binary")
		if result != (ProbeResult{}) {
			t.Errorf("got %+v, want {found: false}", result)
		}
	})
}

// The acceptance cases of the port: shell-only heads are not found, and a
// pipe ends the head token.
func TestHeadTokenShellForms(t *testing.T) {
	for _, command := range []string{"FOO=1 make", `"x y" z`} {
		if got, ok := HeadToken(command); ok {
			t.Errorf("HeadToken(%q) = %q, true; want not found", command, got)
		}
	}
	if got, ok := HeadToken("npm test | tee x"); !ok || got != "npm" {
		t.Errorf("HeadToken(%q) = %q, %v; want npm, true", "npm test | tee x", got, ok)
	}
}

// installFakeNode puts the test binary on PATH as `node`, acting in mode.
// It returns the path the fake creates as soon as it starts (fakeReadyEnv).
func installFakeNode(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	name := "node"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fake := filepath.Join(dir, name)
	installBinary(t, fake)
	// Registered after t.TempDir, so it runs first. A killed fake can still be
	// exiting when the test ends (ProbeCli stops waiting for descendants after
	// process.StdioDrain), and Windows refuses to delete a running image, so
	// TempDir's cleanup failed with "Access is denied". Wait until the image
	// can be removed.
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for {
			err := os.Remove(fake)
			if err == nil || os.IsNotExist(err) || !time.Now().Before(deadline) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeCLIEnv, mode)
	ready := filepath.Join(t.TempDir(), "started")
	t.Setenv(fakeReadyEnv, ready)
	return ready
}

// shortenProbeTimeout sets PROBE_TIMEOUT_MS to ms for one test.
func shortenProbeTimeout(t *testing.T, ms int) {
	t.Helper()
	original := probeTimeoutMs
	probeTimeoutMs = ms
	t.Cleanup(func() { probeTimeoutMs = original })
}

// probeWithin runs ProbeCli and fails the test if it does not return in
// well under the fake's one-minute hang: the probe must have killed it.
func probeWithin(t *testing.T, ctx context.Context) ProbeResult {
	t.Helper()
	start := time.Now()
	result := ProbeCli(ctx, "node")
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("ProbeCli took %v; the hung CLI was not killed", elapsed)
	}
	return result
}

// started reports whether the fake that writes ready has started.
func started(ready string) bool {
	_, err := os.Stat(ready)
	return err == nil
}

// requireStarted fails the test unless the fake had started, so the kill it
// checks landed on a running CLI rather than on the shell still spawning
// it (ADR 0306).
func requireStarted(t *testing.T, ready string) {
	t.Helper()
	if !started(ready) {
		t.Errorf("the fake CLI never started; the kill did not land mid-run")
	}
}

// killLandsAfter is how long the timer-driven kills wait: long enough for
// the shell to have started the fake even with the whole suite running.
const killLandsAfter = 3 * time.Second

// ProbeCli's timeout and cancellation (ADR 0243). The TypeScript has no
// such tests; these pin the Go behaviour.
func TestProbeCliTimeoutAndCancel(t *testing.T) {
	t.Run("kills a hung CLI and reports the timeout", func(t *testing.T) {
		ready := installFakeNode(t, fakeCLIHang)
		shortenProbeTimeout(t, int(killLandsAfter/time.Millisecond))

		result := probeWithin(t, context.Background())
		want := ProbeResult{Found: true, Error: "timed out after 3000ms"}
		if result != want {
			t.Errorf("got %+v, want %+v", result, want)
		}
		requireStarted(t, ready)
	})

	t.Run("kills the CLI when the context is cancelled mid-run", func(t *testing.T) {
		ready := installFakeNode(t, fakeCLIHang)
		shortenProbeTimeout(t, 60_000)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// Cancelled once the fake is running, or after 20s regardless.
		go func() {
			deadline := time.Now().Add(20 * time.Second)
			for !started(ready) && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			cancel()
		}()

		result := probeWithin(t, ctx)
		want := ProbeResult{Found: true, Error: "probe cancelled: context canceled"}
		if result != want {
			t.Errorf("got %+v, want %+v", result, want)
		}
		requireStarted(t, ready)
	})

	t.Run("reports a deadline that passes mid-run with the context's error", func(t *testing.T) {
		ready := installFakeNode(t, fakeCLIHang)
		shortenProbeTimeout(t, 60_000)

		ctx, cancel := context.WithTimeout(context.Background(), killLandsAfter)
		defer cancel()
		result := probeWithin(t, ctx)
		want := ProbeResult{Found: true, Error: "probe cancelled: context deadline exceeded"}
		if result != want {
			t.Errorf("got %+v, want %+v", result, want)
		}
		requireStarted(t, ready)
	})

	t.Run("a CLI that exits before the timeout or a cancel is not killed", func(t *testing.T) {
		installFakeNode(t, "1")
		shortenProbeTimeout(t, 60_000)

		ctx, cancel := context.WithCancel(context.Background())
		result := ProbeCli(ctx, "node")
		cancel()
		want := ProbeResult{Found: true, Version: fakeCLIVersion}
		if result != want {
			t.Errorf("got %+v, want %+v", result, want)
		}
	})
}

// docs/HANDOFF.md H3c 'Processes outlive their attempt' (ADR 0311). The CLI
// starts a background child and exits 0; once ProbeCli returns, the child
// is gone with the rest of the probe's job object or process group.
func TestProbeCliEndsWhatTheCLILeftRunning(t *testing.T) {
	installFakeNode(t, fakeCLIBackground)
	result := ProbeCli(context.Background(), "node")
	if !result.Found {
		t.Fatalf("got %+v, want a found CLI", result)
	}
	pid, err := strconv.Atoi(result.Version)
	if err != nil {
		t.Fatalf("no child pid in version %q", result.Version)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
			_ = p.Release()
		}
	})
	if !gone(pid, 10*time.Second) {
		t.Errorf("background child %d outlived the probe", pid)
	}
}
