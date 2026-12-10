package stop

import (
	"bytes"
	"errors"
	"os/exec"
)

// realExec runs a command to completion with stdin and stdout on the null
// device and stderr captured, as the TypeScript's spawnSync does. A command
// that cannot start is an ExecResult with Error set (Go's start error text);
// one ended by a signal has a nil Status, as Node reports null.
func realExec(command string, args []string) (ExecResult, error) {
	cmd := exec.Command(command, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	hideWindow(cmd)
	err := cmd.Run()
	if err == nil {
		zero := 0
		return ExecResult{Status: &zero, Stderr: stderr.String()}, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		text := err.Error()
		return ExecResult{Error: &text}, nil
	}
	if !exit.Exited() {
		return ExecResult{Stderr: stderr.String()}, nil
	}
	code := exit.ExitCode()
	return ExecResult{Status: &code, Stderr: stderr.String()}, nil
}
