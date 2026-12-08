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
	f := jsNumber(s)
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	if f < -9.223372036854775808e18 || f >= 9.223372036854775808e18 {
		return 0, false
	}
	return int(f), true
}

// jsNumber is JavaScript's Number(s) for a string: surrounding whitespace is
// ignored, "" is 0, 0x/0o/0b prefixes (unsigned) and decimal literals with
// an optional sign, fraction and exponent are read, and anything else is
// NaN. Numeric separators are not allowed.
func jsNumber(s string) float64 {
	s = jsstr.Trim(s)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			v := 0.0
			for _, c := range s[2:] {
				d := digitValue(c)
				if d < 0 || d >= base {
					return math.NaN()
				}
				v = v*float64(base) + float64(d)
			}
			return v
		}
	}
	body := s
	sign := 1.0
	switch body[0] {
	case '+':
		body = body[1:]
	case '-':
		sign, body = -1, body[1:]
	}
	if body == "Infinity" {
		return math.Inf(int(sign))
	}
	if !isDecimalLiteral(body) {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(body, 64)
	if err != nil {
		// Out of range: ParseFloat returns ±Inf with the error, as Number does.
		var numErr *strconv.NumError
		if errors.As(err, &numErr) && errors.Is(numErr.Err, strconv.ErrRange) {
			return sign * f
		}
		return math.NaN()
	}
	return sign * f
}

func digitValue(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 10
	}
	return -1
}

// isDecimalLiteral reports whether s is an unsigned StrUnsignedDecimalLiteral
// other than Infinity: digits with an optional fraction, or a fraction
// alone, then an optional exponent.
func isDecimalLiteral(s string) bool {
	i, n := 0, len(s)
	digits := func() int {
		start := i
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i - start
	}
	intDigits := digits()
	fracDigits := 0
	if i < n && s[i] == '.' {
		i++
		fracDigits = digits()
	}
	if intDigits == 0 && fracDigits == 0 {
		return false
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < n && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == n
}
