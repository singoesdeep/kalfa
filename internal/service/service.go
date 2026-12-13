// Package service registers, removes and reports a per-user job that runs
// `kalfa auto --resume --if-needed` in one repository at logon: a Task
// Scheduler task on Windows (schtasks), a systemd --user unit on Linux and a
// LaunchAgent on macOS (ADR 0321).
//
// Everything that touches the machine goes through System, so a test chooses
// the platform, the home directory, the executable and the command runner,
// and nothing is ever registered for real.
package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

// Args is what the job runs after the kalfa executable.
var Args = []string{"auto", "--resume", "--if-needed"}

// Runner runs a system tool (schtasks, systemctl, launchctl), found on PATH,
// and returns its combined output. A non-zero exit is an error.
type Runner func(name string, args ...string) (output string, err error)

// System is the machine a job is registered on.
type System struct {
	// GOOS picks the scheduler: "windows", "linux" or "darwin".
	GOOS string
	// Exe is the kalfa executable the job runs: the one that ran install.
	Exe string
	// Home is the user's home directory (LaunchAgents live under it).
	Home string
	// ConfigHome is $XDG_CONFIG_HOME, else Home/.config (systemd user units).
	ConfigHome string
	// User is the account the Windows logon trigger is for (DOMAIN\name).
	User string
	// UID is the user's id, for launchctl's gui/<uid> domain.
	UID int
	// Path is the PATH the job gets on Linux and macOS, where systemd and
	// launchd would otherwise give it a minimal one without claude, codex or
	// the gates' tools. Windows tasks get the user's own environment.
	Path string
	// Run runs a system tool.
	Run Runner
}

// Real is this machine, running the executable that is running now.
func Real() (System, error) {
	sys := System{GOOS: runtime.GOOS, UID: os.Getuid(), Path: os.Getenv("PATH"), Run: execRunner}
	exe, err := os.Executable()
	if err != nil {
		return sys, fmt.Errorf("cannot find the kalfa executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	sys.Exe = exe
	if home, err := os.UserHomeDir(); err == nil {
		sys.Home = home
	}
	sys.ConfigHome = os.Getenv("XDG_CONFIG_HOME")
	if sys.ConfigHome == "" && sys.Home != "" {
		sys.ConfigHome = filepath.Join(sys.Home, ".config")
	}
	if u, err := user.Current(); err == nil {
		sys.User = u.Username
	}
	return sys, nil
}

func execRunner(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

// Name is the job's name for the repository at repo: "kalfa-auto-" and the
// first 10 hex digits of the SHA-256 of its cleaned absolute path, folded to
// lower case on Windows, where paths are case-insensitive.
func Name(goos, repo string) string {
	p := filepath.Clean(repo)
	if goos == "windows" {
		p = strings.ToLower(p)
	}
	sum := sha256.Sum256([]byte(p))
	return "kalfa-auto-" + hex.EncodeToString(sum[:])[:10]
}

// Marker is in every file and task install writes; uninstall removes only
// what carries it.
const Marker = "Written by kalfa service install"

// logPath is repo/.kalfa/service.log, spelled for the job's platform.
func logPath(goos, repo string) string {
	if goos == "windows" {
		return strings.TrimRight(repo, `\/`) + `\.kalfa\service.log`
	}
	return strings.TrimRight(repo, "/") + "/.kalfa/service.log"
}

// ErrRefused is returned when the system tool refused to register the job;
// the message has been written and nothing is left registered.
var ErrRefused = errors.New("nothing was registered")

func (s System) check() error {
	switch s.GOOS {
	case "windows", "linux", "darwin":
	default:
		return fmt.Errorf("kalfa service supports Windows, Linux and macOS, not %s", s.GOOS)
	}
	if s.Run == nil {
		return errors.New("no command runner")
	}
	return nil
}

// Install registers the job for repo and writes exactly what it registered.
func Install(s System, repo string, w io.Writer) error {
	if err := s.check(); err != nil {
		return err
	}
	if s.Exe == "" {
		return errors.New("cannot find the kalfa executable")
	}
	if isTemporaryBuild(s.Exe) {
		return fmt.Errorf("%s is a temporary build (go run); install kalfa (go install ./cmd/kalfa) and run kalfa service install with it", s.Exe)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".kalfa"), 0o755); err != nil {
		return err
	}
	switch s.GOOS {
	case "windows":
		return installWindows(s, repo, w)
	case "linux":
		return installLinux(s, repo, w)
	default:
		return installDarwin(s, repo, w)
	}
}

// Uninstall removes the job install made for repo, and nothing else.
func Uninstall(s System, repo string, w io.Writer) error {
	if err := s.check(); err != nil {
		return err
	}
	switch s.GOOS {
	case "windows":
		return uninstallWindows(s, repo, w)
	case "linux":
		return uninstallLinux(s, repo, w)
	default:
		return uninstallDarwin(s, repo, w)
	}
}

// Status writes whether the job for repo is registered and its last result.
func Status(s System, repo string, w io.Writer) error {
	if err := s.check(); err != nil {
		return err
	}
	switch s.GOOS {
	case "windows":
		return statusWindows(s, repo, w)
	case "linux":
		return statusLinux(s, repo, w)
	default:
		return statusDarwin(s, repo, w)
	}
}

// isTemporaryBuild is true for the binary `go run` builds in a go-build
// directory and deletes afterwards: a job pointing at it would never start.
func isTemporaryBuild(exe string) bool {
	return strings.Contains(filepath.ToSlash(exe), "/go-build")
}

// commandLine is name and args as one line, each argument with spaces quoted.
func commandLine(name string, args ...string) string {
	parts := []string{name}
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\"") {
			a = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

func writef(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

// indent prefixes every line of text with two spaces.
func indent(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n") + "\n"
}

// fileWithMarker reads path: exists is false when there is no file, ours is
// true when it carries Marker.
func fileWithMarker(path string) (exists, ours bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, strings.Contains(string(data), Marker), nil
}
