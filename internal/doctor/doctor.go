// Package doctor ports src/doctor/: the checks behind `kalfa doctor` and the
// report they render as.
package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/browser"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
)

// CheckStatus is the status of one check: "ok", "warn", "fail" or "skip".
type CheckStatus string

// The four check statuses.
const (
	StatusOK   CheckStatus = "ok"
	StatusWarn CheckStatus = "warn"
	StatusFail CheckStatus = "fail"
	StatusSkip CheckStatus = "skip"
)

// Check is one line of the doctor report.
type Check struct {
	// ID is a stable machine identifier, e.g. 'git-clean', 'gate:typecheck'.
	ID string
	// Label is the human label for the report's second column.
	Label  string
	Status CheckStatus
	// Detail is a one-line explanation; "" when there is nothing to add.
	Detail string
	// Lines are extra indented lines. nil is the TypeScript's absent
	// `lines`; a non-nil empty slice is `lines: []` (ADR 0242).
	Lines []string
	// Remedy is what the operator should do; "" is absent.
	Remedy string
}

// checkJSON is Check's JSON shape, in the TypeScript's key order.
type checkJSON struct {
	ID     string      `json:"id"`
	Label  string      `json:"label"`
	Status CheckStatus `json:"status"`
	Detail string      `json:"detail"`
	Lines  *[]string   `json:"lines,omitempty"`
	Remedy string      `json:"remedy,omitempty"`
}

// MarshalJSON writes the check's keys as JSON.stringify does: `lines` only
// when present (even if empty), `remedy` only when set. The byte shape of
// `kalfa doctor --json` as a whole is RunDoctor's to settle (ADR 0242).
func (c Check) MarshalJSON() ([]byte, error) {
	out := checkJSON{ID: c.ID, Label: c.Label, Status: c.Status, Detail: c.Detail, Remedy: c.Remedy}
	if c.Lines != nil {
		lines := c.Lines
		out.Lines = &lines
	}
	// No HTML escaping here, so the caller's encoder decides it.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// UnmarshalJSON reads the shape MarshalJSON writes.
func (c *Check) UnmarshalJSON(data []byte) error {
	var in checkJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	*c = Check{ID: in.ID, Label: in.Label, Status: in.Status, Detail: in.Detail, Remedy: in.Remedy}
	if in.Lines != nil {
		c.Lines = *in.Lines
		if c.Lines == nil {
			c.Lines = []string{}
		}
	}
	return nil
}

// Counts is how many checks ended in each status.
type Counts struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
	Skip int `json:"skip"`
}

// DoctorReport is the result of the doctor checks.
type DoctorReport struct {
	// OK is true when no check has status 'fail'. Drives the exit code.
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
	Counts Counts  `json:"counts"`
}

// DoctorOptions are the options of the doctor run.
type DoctorOptions struct {
	Cwd string
	// ConfigPath and PlanPath are "" when not given (ADR 0242).
	ConfigPath string
	PlanPath   string
	// Probe replaces ProbeCli; nil means ProbeCli. An error is the
	// TypeScript probe's rejection.
	Probe func(ctx context.Context, binary string) (ProbeResult, error)
	// CapabilityProbe replaces capability.ProbeCLI for what the capabilities
	// check asks beyond `--version`, which Probe has already answered
	// (ADR 0343); nil means capability.ProbeCLI.
	CapabilityProbe capability.Probe
	// FindBrowser finds the browser `kalfa snap` would use, without starting
	// it; nil means browser.Finder{}.Find.
	FindBrowser func() (browser.Browser, error)
}

// ProbeResult is what a `<binary> --version` probe found. Version and Error
// are "" when absent.
type ProbeResult struct {
	Found   bool
	Version string
	Error   string
}

var headTokenTerminators = []string{" ", "\t", ";", "|", "&", ">", "<", "\n"}

const unresolvableTokenChars = "$`(="

// HeadToken is headToken: the command's first word, or false when there is
// none or it cannot be resolved without a shell (a quote, an inline env
// assignment, a substitution).
func HeadToken(command string) (string, bool) {
	trimmed := jsstr.Trim(command)
	if trimmed == "" {
		return "", false
	}

	end := len(trimmed)
	for _, terminator := range headTokenTerminators {
		if idx := strings.Index(trimmed, terminator); idx != -1 && idx < end {
			end = idx
		}
	}
	token := trimmed[:end]

	if strings.HasPrefix(token, `"`) || strings.HasPrefix(token, "'") {
		return "", false
	}
	if strings.ContainsAny(token, unresolvableTokenChars) {
		return "", false
	}
	return token, true
}

const defaultPathext = ".COM;.EXE;.BAT;.CMD"

// isExistingFile is statSync(path).isFile(), following links. A stat error
// of any kind is "no file".
// TODO(port): ADR 0242 — statSync throws on errors other than ENOENT.
func isExistingFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// absolute is Node's path.resolve(p): absolute and clean.
func absolute(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// resolve is node's path.resolve(cwd, p). cwd is made absolute first. On
// Windows it keeps path.win32 semantics where filepath.Join differs:
//   - a rooted path without a volume (`\x`, `/x`) resolves on cwd's volume;
//   - a drive-relative path (`C:x`) resolves against cwd when the drive is
//     cwd's, otherwise against that drive's current directory, and keeps
//     p's spelling of the drive letter (`c:x` from `C:\repo` is `c:\repo\x`);
//   - a result that is a bare UNC root keeps the trailing separator Node
//     always writes for a root (`\\server\share\`).
func resolve(cwd, p string) string {
	return uncRoot(resolveFrom(absolute(cwd), p))
}

// uncRoot gives a path that is only a UNC volume its trailing separator.
// A device path's volume (`\\?\C:`, `\\.\pipe`) stays as it is, as in Node.
func uncRoot(p string) string {
	if len(p) < 3 || !os.IsPathSeparator(p[0]) || !os.IsPathSeparator(p[1]) || filepath.VolumeName(p) != p {
		return p
	}
	if len(p) > 3 && (p[2] == '?' || p[2] == '.') && os.IsPathSeparator(p[3]) {
		return p
	}
	return p + string(filepath.Separator)
}

// resolveFrom is resolve for an absolute abs, before the UNC-root step.
func resolveFrom(abs, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if vol := filepath.VolumeName(p); vol != "" {
		absVol := filepath.VolumeName(abs)
		if strings.EqualFold(vol, absVol) {
			return filepath.Join(vol+abs[len(absVol):], p[len(vol):])
		}
		resolved := absolute(p)
		if strings.EqualFold(filepath.VolumeName(resolved), vol) {
			return vol + resolved[len(vol):]
		}
		return resolved
	}
	if p != "" && os.IsPathSeparator(p[0]) {
		return filepath.Clean(filepath.VolumeName(abs) + p)
	}
	return filepath.Join(abs, p)
}

// ResolveExecutable is resolveExecutable: the file a head token would run,
// searching PATH (and PATHEXT on Windows) unless the token has a separator.
func ResolveExecutable(token, cwd string) (string, bool) {
	if strings.ContainsAny(token, `/\`) {
		candidate := resolve(cwd, token)
		if isExistingFile(candidate) {
			return candidate, true
		}
		return "", false
	}

	for _, dir := range strings.Split(os.Getenv("PATH"), string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}
		absDir := resolve(cwd, dir)
		if runtime.GOOS == "windows" {
			bare := filepath.Join(absDir, token)
			if isExistingFile(bare) {
				return bare, true
			}
			pathext, ok := os.LookupEnv("PATHEXT")
			if !ok {
				pathext = defaultPathext
			}
			for _, ext := range strings.Split(pathext, ";") {
				if ext == "" {
					continue
				}
				withExt := filepath.Join(absDir, token+ext)
				if isExistingFile(withExt) {
					return withExt, true
				}
			}
		} else {
			candidate := filepath.Join(absDir, token)
			if isExistingFile(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

// probeTimeoutMs is PROBE_TIMEOUT_MS. A variable only so tests can shorten
// it; nothing else assigns it.
var probeTimeoutMs = 10000

// probeCommand builds the probe's process: on Windows a shell, for the .cmd
// shims, with the command line built by hand; elsewhere the binary itself.
func probeCommand(binary string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return process.ShellCommand(strings.Join([]string{agents.QuoteForCmd(binary), "--version"}, " "))
	}
	return exec.Command(binary, "--version")
}

// ProbeCli is probeCli: it runs `<binary> --version` with a hard timeout.
// It never fails: a binary that cannot be started is Found false.
// Cancelling ctx kills the probe as the timeout does (ADR 0243).
func ProbeCli(ctx context.Context, binary string) ProbeResult {
	// An already-cancelled context starts nothing, as exec.CommandContext
	// does. Started and killed at once, the Windows shell can spawn the CLI
	// after taskkill has listed the tree, which orphans it (ADR 0306).
	if err := ctx.Err(); err != nil {
		return ProbeResult{Found: true, Error: "probe cancelled: " + err.Error()}
	}
	cmd := probeCommand(binary)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// stdin.end(''): an empty, closed stdin.
	cmd.Stdin = strings.NewReader("")
	// A descendant that outlives the kill must not keep the probe from
	// returning (ADR 0243).
	cmd.WaitDelay = process.StdioDrain
	// In its own job object or process group, ended once the probe is
	// over, however it ends (ADR 0311).
	group, err := process.Start(cmd)
	if err != nil {
		// ENOENT, a NUL byte in the name, and any other spawn error are
		// equally "not usable" from the operator's point of view.
		return ProbeResult{}
	}

	var mu sync.Mutex
	settled, timedOut := false, false
	var cancelErr error
	kill := func(onKill func()) {
		mu.Lock()
		if settled || timedOut || cancelErr != nil {
			mu.Unlock()
			return
		}
		onKill()
		mu.Unlock()
		// TODO(port): ADR 0243 — the TypeScript kills only the child; on
		// Windows that is cmd.exe, so the tree is taken instead.
		process.KillTree(cmd.Process, process.KillTreeOptions{Fallback: true})
	}
	timeoutMs := probeTimeoutMs
	timer := time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() {
		kill(func() { timedOut = true })
	})
	stop := context.AfterFunc(ctx, func() {
		kill(func() { cancelErr = ctx.Err() })
	})

	waitErr := cmd.Wait()
	group.Kill()

	mu.Lock()
	settled = true
	timer.Stop()
	stop()
	late, cancelled := timedOut, cancelErr
	mu.Unlock()

	if late {
		return ProbeResult{Found: true, Error: "timed out after " + strconv.Itoa(timeoutMs) + "ms"}
	}
	if cancelled != nil {
		// TODO(port): ADR 0243 — no TypeScript counterpart; Go's error text.
		return ProbeResult{Found: true, Error: "probe cancelled: " + cancelled.Error()}
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return ProbeResult{}
	}

	// Decoded once, at the end (ADR 0243).
	out := stdout.String()
	code := cmd.ProcessState.ExitCode()
	if code == 0 {
		for _, l := range strings.Split(out, "\n") {
			if line := jsstr.Trim(l); line != "" {
				return ProbeResult{Found: true, Version: jsstr.Slice(line, 0, 80)}
			}
		}
		return ProbeResult{Found: true}
	}

	// On Windows the shell means a missing binary doesn't ENOENT — the
	// shell itself exits non-zero having written nothing to stdout.
	if runtime.GOOS == "windows" && jsstr.Trim(out) == "" {
		return ProbeResult{}
	}

	// Node's close code is null for a process ended by a signal.
	codeText := "null"
	if code >= 0 {
		codeText = strconv.Itoa(code)
	}
	msg := "`" + binary + " --version` exited " + codeText
	if trimmedStderr := jsstr.Trim(stderr.String()); trimmedStderr != "" {
		msg += ": " + jsstr.SliceFrom(trimmedStderr, -200)
	}
	return ProbeResult{Found: true, Error: msg}
}

// SameVendorWarning is sameVendorWarning, shared by `doctor` and
// `validate`: false when the reviewer is absent or another vendor.
//
// Still a warning, never a failure: a claude reviewer is a supported setup
// and real review. It is weaker, because a model from the same vendor tends
// to share the builder's blind spots — and the identical model, reviewing
// what it would itself have written, is the weakest case of all.
func SameVendorWarning(cfg config.Config) (string, []string, bool) {
	builder := cfg.Agents.Builder
	reviewer := cfg.Agents.Reviewer
	if reviewer == nil || reviewer.Provider != builder.Provider {
		return "", nil, false
	}

	name := func(m *string) string {
		if m == nil {
			return "the CLI default"
		}
		return *m
	}
	orEmpty := func(m *string) string {
		if m == nil {
			return ""
		}
		return *m
	}
	identical := orEmpty(builder.Model) == orEmpty(reviewer.Model)
	detail := "builder and reviewer are the same vendor (" + builder.Provider + ") — a same-vendor review is weaker."
	if identical {
		return detail, []string{
			"They are also the same model (" + name(builder.Model) + "): the weakest case — the reviewer " +
				"shares whatever misunderstanding produced the bug.",
			"Use a different model for the reviewer at least (e.g. builder sonnet, reviewer opus); " +
				"a different vendor is better if you have one.",
		}, true
	}
	return detail, []string{
		"Different models (" + name(builder.Model) + " builds, " + name(reviewer.Model) + " reviews) help.",
		"A different vendor is still better if you have one.",
	}, true
}
