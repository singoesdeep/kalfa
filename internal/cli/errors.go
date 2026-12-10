package cli

import (
	"io"
	"strconv"
)

// ExitError ends a command with an exit code. Whatever the command had to
// say has already been written; Run only returns the code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return "exit status " + strconv.Itoa(e.Code) }

// fail ports program.ts fail(): 'kalfa: <message>' on stderr and exit code 1.
func fail(env *Env, msg string) error {
	writeString(env.Stderr, "kalfa: "+msg+"\n")
	return &ExitError{Code: 1}
}

func writeString(w io.Writer, s string) {
	_, _ = io.WriteString(w, s)
}
