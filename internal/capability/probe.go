package capability

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/process"
)

// Probe runs a CLI with args and returns what it wrote to stdout. A CLI that
// cannot be started, does not exit 0 or takes too long is an error.
type Probe func(ctx context.Context, binary string, args ...string) (output string, err error)

// probeTimeout is the limit of doctor.ProbeCli. A variable only so tests can
// shorten it; nothing else assigns it.
var probeTimeout = 10 * time.Second

// probeCommand builds the probe's process: on Windows a shell, for the .cmd
// shims; elsewhere the binary itself. Detect passes only fixed words, so
// nothing is quoted, and a word that would need it is refused.
func probeCommand(binary string, args []string) (*exec.Cmd, error) {
	if runtime.GOOS != "windows" {
		return exec.Command(binary, args...), nil
	}
	words := append([]string{binary}, args...)
	for _, word := range words {
		if word == "" || strings.ContainsAny(word, " \t\r\n\"^&|<>()%!") {
			return nil, fmt.Errorf("cannot pass %q to cmd.exe", word)
		}
	}
	return process.ShellCommand(strings.Join(words, " ")), nil
}

// ProbeCLI is the real Probe. It has 10 seconds, and ends with every process
// it started, as doctor.ProbeCli does (ADR 0243, ADR 0311).
func ProbeCLI(ctx context.Context, binary string, args ...string) (string, error) {
	name := strings.Join(append([]string{binary}, args...), " ")
	// An already-cancelled context starts nothing (ADR 0306).
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("`%s` was not run: %w", name, err)
	}
	cmd, err := probeCommand(binary, args)
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Stdin = strings.NewReader("")
	cmd.WaitDelay = process.StdioDrain
	group, err := process.Start(cmd)
	if err != nil {
		return "", fmt.Errorf("`%s` did not start: %w", name, err)
	}

	limit := probeTimeout
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	stop := context.AfterFunc(limited, func() {
		process.KillTree(cmd.Process, process.KillTreeOptions{Fallback: true})
	})
	waitErr := cmd.Wait()
	finished := stop()
	group.Kill()

	if !finished {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("`%s` was cancelled: %w", name, err)
		}
		return "", fmt.Errorf("`%s` timed out after %s", name, limit)
	}
	// A background child that kept the pipes open does not spoil an answer
	// the CLI gave before it exited 0.
	if waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return "", fmt.Errorf("`%s` failed: %w%s", name, waitErr, lastLine(stderr.String()))
	}
	return stdout.String(), nil
}

// lastLine is ": " and the last non-empty line of text, at most 200 runes of
// it, or "" when there is none.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	line := []rune(strings.TrimSpace(lines[len(lines)-1]))
	if len(line) == 0 {
		return ""
	}
	if len(line) > 200 {
		line = line[:200]
	}
	return ": " + string(line)
}
