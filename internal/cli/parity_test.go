package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// goldenVersion is the version the TypeScript printed when the goldens
// were generated (ADR 0307).
const goldenVersion = "0.1.0"

var parityRoot = filepath.Join("..", "..", "testdata", "parity", "cli")

// run is Run in a temporary directory, with stdout and stderr captured.
func run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, Env{Cwd: t.TempDir(), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
	return out.String(), errOut.String(), code
}

// testdata/parity/cli/help: `<path> --help` prints each page on stdout and exits 0.
func TestHelpGoldens(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(parityRoot, "help", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no help goldens: %v", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".txt")
		t.Run(name, func(t *testing.T) {
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			args := append(strings.Split(name, "-")[1:], "--help")
			stdout, stderr, code := run(t, args...)
			if stdout != string(want) || stderr != "" || code != 0 {
				t.Errorf("%v: code %d, stderr %q\ngot:\n%s\nwant:\n%s", args, code, stderr, stdout, want)
			}
		})
	}
}

// addedHelpEntries are the entries, in the root help page, of the commands
// added since the parse-error goldens were recorded: each one's line and those
// its description continues on.
var addedHelpEntries = regexp.MustCompile(`(?m)^  (?:audit|snap) .*\n(?:   .*\n)*`)

// testdata/parity/cli/errors: what commander writes, and its exit code, for
// argv that fails or exits while parsing.
func TestParseErrorGoldens(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(parityRoot, "errors", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Args     []string `json:"args"`
		Stdout   string   `json:"stdout"`
		Stderr   string   `json:"stderr"`
		ExitCode int      `json:"exitCode"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	// These goldens hold the root help page from before the commands in
	// addedHelpEntries. The current page is the help golden (ADR 0360).
	rootHelp := readFile(t, filepath.Join(parityRoot, "help", "kalfa.txt"))
	recordedRootHelp := ""
	for _, c := range cases {
		if len(c.Args) == 1 && c.Args[0] == "--help" {
			recordedRootHelp = c.Stdout
		}
	}
	if withoutAdded := addedHelpEntries.ReplaceAllString(rootHelp, ""); recordedRootHelp == "" || withoutAdded != recordedRootHelp {
		t.Fatalf("help/kalfa.txt differs from the recorded root help in more than the added entries\ngot:\n%s\nwant:\n%s", withoutAdded, recordedRootHelp)
	}
	for _, c := range cases {
		label, _ := json.Marshal(c.Args)
		t.Run(string(label), func(t *testing.T) {
			stdout, stderr, code := run(t, c.Args...)
			// The goldens were recorded from the TypeScript, whose version
			// was 0.1.0; the version now comes from the build (ADR 0308).
			if c.Stdout == goldenVersion+"\n" {
				c.Stdout = Version + "\n"
			}
			c.Stdout = strings.ReplaceAll(c.Stdout, recordedRootHelp, rootHelp)
			c.Stderr = strings.ReplaceAll(c.Stderr, recordedRootHelp, rootHelp)
			if stdout != c.Stdout {
				t.Errorf("stdout\ngot:  %q\nwant: %q", stdout, c.Stdout)
			}
			if stderr != c.Stderr {
				t.Errorf("stderr\ngot:  %q\nwant: %q", stderr, c.Stderr)
			}
			if code != c.ExitCode {
				t.Errorf("exit code %d, want %d", code, c.ExitCode)
			}
		})
	}
}

// TestVersion checks that `kalfa --version` prints Version. A test binary
// gets no -ldflags and the go command stamps no module version into it, so
// Version is "dev" here (ADR 0308); version_test.go covers the other sources.
func TestVersion(t *testing.T) {
	if Version != "dev" {
		t.Errorf("Version %q, want %q", Version, "dev")
	}
	stdout, stderr, code := run(t, "--version")
	if stdout != Version+"\n" || stderr != "" || code != 0 {
		t.Errorf("--version: %q %q %d", stdout, stderr, code)
	}
}

func TestExitCode(t *testing.T) {
	var errOut bytes.Buffer
	env := &Env{Stderr: &errOut}
	if got := exitCode(env, nil); got != 0 {
		t.Errorf("nil: %d", got)
	}
	if got := exitCode(env, &ExitError{Code: 130}); got != 130 || errOut.Len() != 0 {
		t.Errorf("ExitError: %d %q", got, errOut.String())
	}
	if got := exitCode(env, errors.New("boom")); got != 1 || errOut.String() != "kalfa: boom\n" {
		t.Errorf("other error: %d %q", got, errOut.String())
	}
}

// Ported from tests/panel-server.test.ts, describe('the commander program').
func TestTheCommanderProgram(t *testing.T) {
	t.Run("is importable without parsing process.argv, and has a panel command with --port", func(t *testing.T) {
		program := newProgram(&Env{Cwd: t.TempDir()})
		names := map[string]bool{}
		for _, c := range program.commands {
			names[c.name] = true
		}
		for _, want := range []string{"init", "validate", "contract", "doctor", "status", "followup", "stop", "spec", "plan", "run", "panel"} {
			if !names[want] {
				t.Errorf("no %s command", want)
			}
		}
		panel := program.findCommand("panel")
		if panel == nil {
			t.Fatal("no panel command")
		}
		port := panel.findOption("--port")
		if port == nil || port.def == nil || *port.def != "4517" {
			t.Errorf("--port default: %+v", port)
		}
		if program.version != Version {
			t.Errorf("version %q", program.version)
		}
		if program.cobra.Version != Version {
			t.Errorf("cobra version %q", program.cobra.Version)
		}
	})
	t.Run("builds a fresh program each time", func(t *testing.T) {
		env := &Env{}
		if newProgram(env) == newProgram(env) {
			t.Error("same program twice")
		}
	})
}

// An action sees what was parsed: defaults, cli values, parser results and
// the --no-x negation.
func TestInvocation(t *testing.T) {
	var got *Invocation
	program := newProgram(&Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	capture := func(_ context.Context, inv *Invocation) error { got = inv; return nil }
	program.findCommand("auto").setAction(capture)
	program.findCommand("spec").setAction(capture)

	if err := program.parseCommand(context.Background(), nil, []string{"auto", "--max-rounds", "2", "--max-cost=1.5", "-v", "--fix-severity", "major"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := got.Value("maxRounds"); v != 2 {
		t.Errorf("maxRounds %v", v)
	}
	if v, _ := got.Value("maxCost"); v != 1.5 {
		t.Errorf("maxCost %v", v)
	}
	if s, _ := got.String("fixSeverity"); s != "major" || !got.Bool("verbose") {
		t.Errorf("fixSeverity %q verbose %v", s, got.Bool("verbose"))
	}
	if _, ok := got.Value("plan"); ok {
		t.Error("plan defined without a default")
	}

	program = newProgram(&Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	program.findCommand("spec").setAction(capture)
	if err := program.parseCommand(context.Background(), nil, []string{"spec", "--no-interview", "build it"}); err != nil {
		t.Fatal(err)
	}
	if v, ok := got.Value("interview"); !ok || v != false || got.Source("interview") != "cli" {
		t.Errorf("interview %v %v %q", v, ok, got.Source("interview"))
	}
	if s, _ := got.String("questions"); s != "6" || got.Source("questions") != "default" {
		t.Errorf("questions %q %q", s, got.Source("questions"))
	}
	if len(got.Args) != 1 || got.Args[0] != "build it" {
		t.Errorf("args %q", got.Args)
	}
}
