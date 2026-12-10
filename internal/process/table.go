package process

import (
	"bytes"
	"errors"
	"math"
	"os/exec"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// The process-table helpers from src/runner/stop.ts. They live here, not in
// the runner, because the runner imports process; the runner's stop must
// call these (ADR 0163).

// psCommand is the ps binary ListProcesses runs. Tests replace it.
var psCommand = "ps"

// ParseProcessTable parses `ps -A -o pid=,ppid=` output into [pid, ppid]
// pairs. Each line is trimmed and split on JavaScript whitespace; its first
// two fields are read as JavaScript's Number() reads them (so "0x10" is 16
// and "1e2" is 100), and the row is kept when both are integers and pid is
// positive. Further fields are ignored. A row whose value does not fit an
// int64 is dropped, where JavaScript would keep an imprecise double.
func ParseProcessTable(text string) [][2]int {
	rows := [][2]int{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.FieldsFunc(jsstr.Trim(line), jsstr.IsSpace)
		a, b := "", ""
		hasB := false
		if len(fields) > 0 {
			a = fields[0]
		}
		if len(fields) > 1 {
			b, hasB = fields[1], true
		}
		pid, okPid := jsInteger(a)
		ppid, okPpid := jsInteger(b)
		// A missing second field is undefined in JavaScript, and
		// Number(undefined) is NaN, not Number("") which is 0.
		if okPid && okPpid && hasB && pid > 0 {
			rows = append(rows, [2]int{pid, ppid})
		}
	}
	return rows
}

// DescendantsOf returns every descendant of root in a process table,
// breadth first, children in table order. A row whose pid is its own parent
// is ignored.
func DescendantsOf(root int, table [][2]int) []int {
	children := map[int][]int{}
	for _, row := range table {
		pid, ppid := row[0], row[1]
		if pid == ppid {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	seen := map[int]bool{root: true}
	out := []int{}
	queue := []int{root}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, child := range children[next] {
			if seen[child] {
				continue
			}
			seen[child] = true
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

// ListProcesses returns `ps -A -o pid=,ppid=` output. It fails when ps
// cannot run, or with "ps exited with status N[: stderr]" when ps fails.
func ListProcesses() (string, error) {
	cmd := exec.Command(psCommand, "-A", "-o", "pid=,ppid=")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return "", err
	}
	// Node reports a null status for a child ended by a signal.
	status := "null"
	if exit.Exited() {
		status = strconv.Itoa(exit.ExitCode())
	}
	msg := "ps exited with status " + status
	if detail := jsstr.Trim(stderr.String()); detail != "" {
		msg += ": " + detail
	}
	return "", errors.New(msg)
}

// jsInteger is Number(s) followed by Number.isInteger: it reports the value
// of s when JavaScript's Number() reads s as an integer that fits an int64.
func jsInteger(s string) (int, bool) {
	f := jsstr.Number(s)
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	if f < -9.223372036854775808e18 || f >= 9.223372036854775808e18 {
		return 0, false
	}
	return int(f), true
}
