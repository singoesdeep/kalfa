package agents

import (
	"testing"
	"time"
)

// setLocal swaps time.Local for the test. Tests that call it must not run in
// parallel.
func setLocal(t *testing.T, name string) {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = saved })
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ProviderResetAt has no direct TypeScript test. These cases come from the
// runner-level tests at tests/provider-unavailable.test.ts:243-336 plus edge
// cases; every expectation was taken from the TypeScript providerResetAt
// under Node with TZ=America/Los_Angeles.
func TestProviderResetAt(t *testing.T) {
	setLocal(t, "America/Los_Angeles")
	now := mustTime(t, "2026-12-05T16:00:00Z")
	cases := []struct {
		message string
		want    string // "" means no reset time
	}{
		{"Usage limit reached. Resets at 2026-12-05T16:04:00Z.", "2026-12-05T16:04:00Z"},
		{"Resets at 2026-12-05T08:04:00", "2026-12-05T16:04:00Z"},
		{"You've hit your usage limit · resets 8:04am (America/Los_Angeles)", "2026-12-05T16:04:00Z"},
		{"You've hit your usage limit · resets 2026-12-05T16:04:00Z", "2026-12-05T16:04:00Z"},
		{"resets 2026-12-05T17:00:00Z", "2026-12-05T17:00:00Z"},
		{"Retry after 2 minutes", "2026-12-05T16:02:00Z"},
		{"retry in 30s", "2026-12-05T16:00:30Z"},
		{"retry in 45 seconds", "2026-12-05T16:00:45Z"},
		{"resets in 1.5 hours", "2026-12-05T17:30:00Z"},
		{"resets Dec 6, 5pm (UTC)", "2026-12-06T17:00:00Z"},
		// 3pm UTC has passed and no day was given: tomorrow.
		{"resets 3pm (UTC)", "2026-12-06T15:00:00Z"},
		// A day was given: no roll, even though the time has passed.
		{"resets Dec 5, 3pm (UTC)", "2026-12-05T15:00:00Z"},
		{"resets 25:00 (UTC)", ""},
		{"resets 5pm (Mars/Olympus)", ""},
		{"resets 5pm (Local)", ""},
		{"resets 0:00am (UTC)", ""},
		{"resets Xyz 5, 5pm (UTC)", ""},
		// No zone: the process's local zone.
		{"resets 5pm", "2026-12-06T01:00:00Z"},
		// The TypeScript quirk, kept: without am/pm a bare UTC is dropped and
		// 7:30 is read in the local zone, not as 07:30Z (ADR 0288).
		{"resets 7:30 utc", "2026-12-06T15:30:00Z"},
		{"resets 5pm (+05:30)", "2026-12-06T11:30:00Z"},
		{"resets 5pm (+05)", "2026-12-06T12:00:00Z"},
		{"resets 5pm (+0500)", "2026-12-06T12:00:00Z"},
		// U+2212 MINUS SIGN as the offset's sign.
		{"resets 5pm (" + string(rune(0x2212)) + "05:00)", "2026-12-05T22:00:00Z"},
		// The ISO lookahead: Z wins before it is tried; a word character fails it.
		{"resets 2026-12-05T16:04:00Zebra", "2026-12-05T16:04:00Z"},
		{"resets 2026-12-05T16:04:00x", ""},
		{"resets 2026-12-05T16:04:00.5Z", "2026-12-05T16:04:00.5Z"},
		{"resets 2026-02-31T10:00Z", "2026-03-03T10:00:00Z"},
		{"no hint here", ""},
	}
	for _, c := range cases {
		t.Run(c.message, func(t *testing.T) {
			got, ok := ProviderResetAt(c.message, now)
			if c.want == "" {
				if ok {
					t.Fatalf("got %s, want none", got.Format(time.RFC3339Nano))
				}
				return
			}
			if want := mustTime(t, c.want); !ok || !got.Equal(want) {
				t.Fatalf("got %s %v, want %s", got.Format(time.RFC3339Nano), ok, c.want)
			}
		})
	}
}

func TestProviderResetAtSaturates(t *testing.T) {
	now := mustTime(t, "2026-12-05T16:00:00Z")
	got, ok := ProviderResetAt("retry in 99999999999999999999 hours", now)
	if !ok || !got.After(now.Add(100*365*24*time.Hour)) {
		t.Fatalf("got %s %v", got, ok)
	}
}

// Date.parse results pinned with Node 26 (TZ=America/Los_Angeles for the
// zone-less rows).
func TestDateParseISO(t *testing.T) {
	setLocal(t, "America/Los_Angeles")
	cases := []struct{ in, want string }{
		{"2026-12-05t16:04:00Z", "2026-12-05T16:04:00Z"},
		{"2026-12-05T16:04:00z", "2026-12-05T16:04:00Z"},
		{"2026-12-05T16:04:00+0530", "2026-12-05T10:34:00Z"},
		{"2026-12-05t16:04:00+0530", "2026-12-05T10:34:00Z"},
		{"2026-12-05T16:04:00+05:30", "2026-12-05T10:34:00Z"},
		{"2026-12-05T16:04:00-0800", "2026-12-06T00:04:00Z"},
		{"2026-12-05T16:04:00.123456789Z", "2026-12-05T16:04:00.123Z"},
		{"2026-12-05T16:04:00.1Z", "2026-12-05T16:04:00.1Z"},
		{"2026-12-05T24:00:00Z", "2026-12-06T00:00:00Z"},
		{"2026-12-05T24:00:00.000Z", "2026-12-06T00:00:00Z"},
		{"2026-12-05T24:00+0530", "2026-12-05T18:30:00Z"},
		{"2026-12-05T24:00:00.001Z", ""},
		{"2026-12-05T24:00:01Z", ""},
		{"2026-12-05T25:00Z", ""},
		{"2026-13-05T16:04:00Z", ""},
		{"2026-00-05T16:04Z", ""},
		{"2026-12-00T16:04Z", ""},
		{"2026-02-31T16:04:00Z", "2026-03-03T16:04:00Z"},
		{"2026-12-05T16:60:00Z", ""},
		{"2026-12-05T16:04:60Z", ""},
		{"2026-12-05T16:04:00+24:00", ""},
		{"2026-12-05T16:04+0560", ""},
		{"2026-12-05T16:04:00+23:59", "2026-12-04T16:05:00Z"},
		{"2026-12-05T08:04:00", "2026-12-05T16:04:00Z"},
		{"2026-12-05T24:00", "2026-12-06T08:00:00Z"},
		// A skipped hour moves forward; a repeated hour takes its first occurrence.
		{"2026-03-08T02:30", "2026-03-08T10:30:00Z"},
		{"2026-11-01T01:30", "2026-11-01T08:30:00Z"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, ok := dateParseISO(c.in)
			if c.want == "" {
				if ok {
					t.Fatalf("got %d, want NaN", got)
				}
				return
			}
			if want := mustTime(t, c.want).UnixMilli(); !ok || got != want {
				t.Fatalf("got %s %v, want %s", time.UnixMilli(got).UTC().Format(time.RFC3339Nano), ok, c.want)
			}
		})
	}
}
