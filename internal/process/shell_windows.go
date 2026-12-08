package process

import (
	"os"
	"os/exec"
	"syscall"
)

// ShellCommand is Node's spawn(command, {shell: true}): %ComSpec% (cmd.exe
// when unset or empty) with the command line `<shell> /d /s /c "<command>"`,
// passed verbatim as Node's windowsVerbatimArguments does. Nothing in
// command is escaped; cmd.exe's /s strips the outer quotes.
func ShellCommand(command string) *exec.Cmd {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	cmd := exec.Command(shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: shell + ` /d /s /c "` + command + `"`}
	return cmd
}
