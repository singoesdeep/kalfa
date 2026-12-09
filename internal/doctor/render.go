package doctor

import (
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// Rendering for `kalfa doctor` (src/doctor/render.ts).
//
// The report is read in one of two moods: before a first run, where you want
// to know what to install, and after something went wrong at 3am, where you
// want the one line that explains it. Both want the same thing — status, then
// the remedy — so failures carry an explicit next action and everything else
// stays to one line.

var symbol = map[CheckStatus]string{
	StatusOK:   "ok  ",
	StatusWarn: "warn",
	StatusFail: "FAIL",
	StatusSkip: "skip",
}

// padEnd is String.prototype.padEnd with spaces, counted in UTF-16 units.
func padEnd(s string, width int) string {
	if n := jsstr.Len(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// RenderReport is renderReport: the doctor report as text, without a
// trailing newline.
func RenderReport(report DoctorReport) string {
	width := 10
	for _, c := range report.Checks {
		if n := jsstr.Len(c.Label); n > width {
			width = n
		}
	}
	var lines []string

	indent := strings.Repeat(" ", width+10)

	for _, check := range report.Checks {
		// A detail can be multi-line — a config that failed validation lists
		// every problem. Continuation lines are indented to the detail
		// column; left alone they wrap back to the margin and read as
		// separate checks.
		parts := strings.Split(check.Detail, "\n")
		lines = append(lines, jsstr.TrimEnd("  "+symbol[check.Status]+"  "+padEnd(check.Label, width)+"  "+parts[0]))
		for _, line := range parts[1:] {
			lines = append(lines, jsstr.TrimEnd(indent+line))
		}

		for _, extra := range check.Lines {
			lines = append(lines, indent+extra)
		}
		// Remedies are indented under their check rather than collected at
		// the end: the thing you must do belongs next to the thing that is
		// wrong.
		if check.Remedy != "" {
			lines = append(lines, indent+"→ "+check.Remedy)
		}
	}

	counts := report.Counts
	var summary []string
	summary = append(summary, strconv.Itoa(counts.OK)+" ok")
	if counts.Warn > 0 {
		summary = append(summary, strconv.Itoa(counts.Warn)+" warning")
	}
	if counts.Fail > 0 {
		summary = append(summary, strconv.Itoa(counts.Fail)+" failed")
	}
	if counts.Skip > 0 {
		summary = append(summary, strconv.Itoa(counts.Skip)+" skipped")
	}
	lines = append(lines, "", strings.Join(summary, ", "))

	if report.OK {
		lines = append(lines, "\nready — nothing here would stop `kalfa run`.")
	} else {
		lines = append(lines, "\nnot ready — fix the FAIL lines above before running.")
	}

	return strings.Join(lines, "\n")
}
