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
	for _, c := range cases {
		label, _ := json.Marshal(c.Args)
		t.Run(string(label), func(t *testing.T) {
			stdout, stderr, code := run(t, c.Args...)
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

func TestVersionMatchesTypeScript(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "src", "version.ts"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`export const VERSION = '([^']*)'`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no VERSION in src/version.ts")
	}
	if Version != string(m[1]) {
		t.Errorf("Version %q, src/version.ts %q", Version, m[1])
	}
	stdout, stderr, code := run(t, "--version")
	if stdout != Version+"\n" || stderr != "" || code != 0 {
		t.Errorf("--version: %q %q %d", stdout, stderr, code)
	}
}

// Every command of the TypeScript program exists, and each still fails with
// the not-ported message.
func TestNotPortedCommands(t *testing.T) {
	for _, args := range [][]string{
		{"init"}, {"validate"}, {"contract"}, {"doctor"}, {"status"}, {"followup"}, {"stop"},
		{"spec", "a goal"}, {"plan"}, {"run"}, {"auto"},
		{"queue", "add", "a goal"}, {"queue", "list"}, {"queue", "remove", "G1"}, {"queue", "skip", "G1"},
		{"gc"}, {"panel"},
	} {
		name := strings.Join(args, " ")
		if strings.HasPrefix(name, "spec") || strings.HasPrefix(name, "queue add") {
			name = strings.TrimSuffix(name, " a goal")
		}
		name = strings.TrimSuffix(name, " G1")
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := run(t, args...)
			want := "kalfa: kalfa " + name + " is not ported to Go yet\n"
			if stdout != "" || stderr != want || code != 1 {
				t.Errorf("got %q %q %d, want stderr %q and 1", stdout, stderr, code, want)
			}
		})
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
