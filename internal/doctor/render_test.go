package doctor

import (
	"strings"
	"testing"
)

// report is the report() helper of tests/doctor-render.test.ts; over
// adjusts the default.
func report(over func(*DoctorReport)) DoctorReport {
	r := DoctorReport{
		OK: false,
		Checks: []Check{
			{ID: "git-repo", Label: "git repo", Status: StatusOK, Detail: "/tmp/x"},
			{
				ID:     "git-clean",
				Label:  "clean tree",
				Status: StatusFail,
				Detail: "2 uncommitted changes",
				Lines:  []string{" M a.ts", "?? b.ts"},
				Remedy: "commit or stash first",
			},
			{ID: "gates", Label: "gates", Status: StatusSkip, Detail: "config could not be loaded"},
		},
		Counts: Counts{OK: 1, Warn: 0, Fail: 1, Skip: 1},
	}
	if over != nil {
		over(&r)
	}
	return r
}

// findIndex is Array.prototype.findIndex over lines containing sub.
func findIndex(lines []string, sub string) int {
	for i, l := range lines {
		if strings.Contains(l, sub) {
			return i
		}
	}
	return -1
}

func find(t *testing.T, lines []string, sub string) string {
	t.Helper()
	i := findIndex(lines, sub)
	if i < 0 {
		t.Fatalf("no line contains %q", sub)
	}
	return lines[i]
}

func TestRenderReport(t *testing.T) {
	t.Run("puts the remedy next to the thing that is wrong", func(t *testing.T) {
		lines := strings.Split(RenderReport(report(nil)), "\n")
		failIndex := findIndex(lines, "FAIL")
		remedyIndex := findIndex(lines, "→ commit or stash")
		if failIndex < 0 {
			t.Fatalf("no FAIL line")
		}
		// Not collected at the end: you should not have to scroll to find it.
		if remedyIndex-failIndex > 3 {
			t.Errorf("remedy at %d, FAIL at %d", remedyIndex, failIndex)
		}
	})

	t.Run("shows the supporting detail lines under their check", func(t *testing.T) {
		text := RenderReport(report(nil))
		for _, want := range []string{"M a.ts", "?? b.ts"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in:\n%s", want, text)
			}
		}
	})

	t.Run("counts only the statuses that occurred", func(t *testing.T) {
		text := RenderReport(report(nil))
		for _, want := range []string{"1 ok", "1 failed", "1 skipped"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in:\n%s", want, text)
			}
		}
		if strings.Contains(text, "warning") {
			t.Errorf("unexpected warning in:\n%s", text)
		}
	})

	t.Run("says plainly whether a run would be stopped", func(t *testing.T) {
		if text := RenderReport(report(nil)); !strings.Contains(text, "not ready") {
			t.Errorf("missing not ready in:\n%s", text)
		}
		text := RenderReport(report(func(r *DoctorReport) {
			r.OK = true
			r.Counts = Counts{OK: 3}
		}))
		if !strings.Contains(text, "ready — nothing here would stop") {
			t.Errorf("missing ready line in:\n%s", text)
		}
	})

	t.Run("pads labels to a common width so details line up", func(t *testing.T) {
		lines := strings.Split(RenderReport(report(nil)), "\n")
		// The longest label sets the column; a short one is padded to match,
		// so the detail text starts at the same offset on every check line.
		repoLine := find(t, lines, "git repo")
		cleanLine := find(t, lines, "clean tree")
		if a, b := strings.Index(repoLine, "/tmp/x"), strings.Index(cleanLine, "2 uncommitted"); a != b {
			t.Errorf("detail offsets differ: %d vs %d", a, b)
		}
	})
}

// Both defects were reported from a real run of the delivered feature: a
// config that fails validation lists every problem, and those continuation
// lines wrapped back to the margin where they read as separate checks.
func TestRenderReportMultiLineDetails(t *testing.T) {
	multi := DoctorReport{
		OK: false,
		Checks: []Check{
			{ID: "git-repo", Label: "git repo", Status: StatusOK, Detail: "/tmp/x"},
			{
				ID:     "config",
				Label:  "config",
				Status: StatusFail,
				Detail: "kalfa.yaml is not valid:\n(root): review is true but no reviewer\ngates.0.run: required",
				Remedy: "fix the fields listed above",
			},
		},
		Counts: Counts{OK: 1, Fail: 1},
	}

	t.Run("indents continuation lines to the detail column", func(t *testing.T) {
		lines := strings.Split(RenderReport(multi), "\n")
		head := find(t, lines, "is not valid")
		cont := find(t, lines, "(root):")
		if a, b := strings.Index(cont, "(root):"), strings.Index(head, "kalfa.yaml"); a != b {
			t.Errorf("continuation at %d, head detail at %d", a, b)
		}
	})

	t.Run("keeps every problem, not just the first", func(t *testing.T) {
		text := RenderReport(multi)
		for _, want := range []string{"(root): review is true but no reviewer", "gates.0.run: required"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in:\n%s", want, text)
			}
		}
	})

	t.Run("still puts the remedy after the whole detail", func(t *testing.T) {
		lines := strings.Split(RenderReport(multi), "\n")
		if r, g := findIndex(lines, "→ fix the fields"), findIndex(lines, "gates.0.run"); r <= g {
			t.Errorf("remedy at %d, last problem at %d", r, g)
		}
	})
}
