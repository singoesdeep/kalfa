//go:build !windows

package process

import "os/exec"

// ShellCommand is Node's spawn(command, {shell: true}): /bin/sh -c command.
func ShellCommand(command string) *exec.Cmd {
	return exec.Command("/bin/sh", "-c", command)
}
