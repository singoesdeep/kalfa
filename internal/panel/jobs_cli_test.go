package panel_test

// The cases of tests/panel-jobs.test.ts that need internal/cli — 'jobs
// through the real CLI' and the autopilot command's help — and the
// TestMain of internal/panel's test binary. The TypeScript spawns real
// children as `node -e` scripts and runs the real CLI under tsx; the port
// re-executes this test binary, which TestMain turns into the helper named
// by KALFA_PANEL_JOBS_HELPER: the real CLI (cli.Run) or one of the scripts.
// It lives in package panel_test so internal/panel never imports
// internal/cli outside a test (ADR 0277).

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/cli"
	"github.com/singoesdeep/kalfa/internal/panel"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/prompts"
)

const (
	jobsHelperEnv = "KALFA_PANEL_JOBS_HELPER"
	// cliMarker is the CLI invocation's leading argument in the real-CLI
	// case, standing in for the TypeScript's execArgv and entry.
	cliMarker = "kalfa-cli"
	// helperLife bounds a helper that waits to be killed.
	helperLife = 60 * time.Second
)

func TestMain(m *testing.M) {
	// The runs these tests start, in this process or in a kalfa binary that
	// inherits this environment, take no machine-wide gate slot: they would
	// wait on each other and on every real Kalfa run of this user (ADR 0331).
	_ = os.Setenv(process.InGateSlotEnv, "test")
	// Dispatched before m.Run, so a helper's arguments never reach the
	// testing flag parser.
	switch os.Getenv(jobsHelperEnv) {
	case "":
		os.Exit(m.Run())
	case "cli":
		os.Exit(runCLI())
	case "burst":
		os.Exit(burst())
	case "echo":
		os.Exit(echo())
	case "ready":
		os.Exit(ready())
	default:
		fmt.Fprintln(os.Stderr, "unknown helper", os.Getenv(jobsHelperEnv))
		os.Exit(2)
	}
}

// runCLI is the real CLI, as `kalfa` would run with these arguments.
func runCLI() int {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == cliMarker {
		args = args[1:]
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return cli.Run(context.Background(), args, cli.Env{Cwd: cwd, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
}

// burst prints a first burst, then a second once stdin has data.
func burst() int {
	_, _ = os.Stdout.WriteString("first burst\n")
	buf := make([]byte, 1)
	if _, err := os.Stdin.Read(buf); err != nil {
		return 1
	}
	_, _ = os.Stdout.WriteString("second burst\n")
	return 0
}

// echo echoes every line, and exits 3 on "quit".
func echo() int {
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := scanner.Text()
		_, _ = os.Stdout.WriteString("echo:" + line + "\n")
		if line == "quit" {
			return 3
		}
	}
	return 0
}

// ready says so and waits to be killed.
func ready() int {
	_, _ = os.Stdout.WriteString("ready\n")
	time.Sleep(helperLife)
	return 0
}

type spawnCall struct {
	name string
	args []string
	opts panel.SpawnOptions
}

func startPanel(t *testing.T, opts panel.ServerOptions) *panel.Server {
	t.Helper()
	if opts.Token == "" {
		opts.Token = "jobs-cli-test-token"
	}
	s := panel.NewServer(opts)
	if _, err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func request(t *testing.T, s *panel.Server, method, target, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, s.Origin()+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Kalfa-Token", s.Token())
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 60 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("not JSON: %q", data)
	}
	return res.StatusCode, v
}

type event struct {
	name string
	data map[string]any
}

// streamToEnd reads a job's stream, authenticated by ?token=, until the
// server ends it.
func streamToEnd(t *testing.T, s *panel.Server, id string) []event {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 60 * time.Second}
	res, err := client.Get(s.Origin() + "/api/jobs/" + id + "/stream?token=" + url.QueryEscape(s.Token()))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var events []event
	for _, frame := range strings.Split(string(data), "\n\n") {
		e := event{name: "message"}
		var lines []string
		for _, line := range strings.Split(frame, "\n") {
			if strings.HasPrefix(line, "event: ") {
				e.name = line[7:]
			} else if strings.HasPrefix(line, "data: ") {
				lines = append(lines, line[6:])
			}
		}
		if len(lines) == 0 {
			continue
		}
		if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &e.data); err != nil {
			t.Fatalf("event %s: %v", e.name, err)
		}
		events = append(events, e)
	}
	return events
}

func TestPanelJobsThroughTheRealCLI(t *testing.T) {
	t.Run("runs `contract` in a temp repository and streams the contract, then exit 0", func(t *testing.T) {
		exe, err := filepath.Abs(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var calls []spawnCall
		spawner := func(name string, args []string, opts panel.SpawnOptions) (panel.Process, error) {
			mu.Lock()
			calls = append(calls, spawnCall{name, append([]string{}, args...), opts})
			mu.Unlock()
			opts.Env = append(os.Environ(), jobsHelperEnv+"=cli")
			return panel.DefaultSpawner(name, args, opts)
		}
		repo := t.TempDir()
		git := exec.Command("git", "init", "-q")
		git.Dir = repo
		if out, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		cliInvocation := panel.CliInvocation{Path: exe, Args: []string{cliMarker}}
		s := startPanel(t, panel.ServerOptions{Cwd: repo, CLI: cliInvocation, Spawner: spawner})

		status, body := request(t, s, "POST", "/api/jobs", `{"command":"contract"}`)
		if status != 201 {
			t.Fatalf("POST: %d %v", status, body)
		}
		job := body["job"].(map[string]any)
		if job["command"] != "contract" || !reflect.DeepEqual(job["argv"], []any{"contract"}) {
			t.Fatalf("job: %v", job)
		}

		events := streamToEnd(t, s, job["id"].(string))
		if len(events) == 0 {
			t.Fatal("no events")
		}
		exit := events[len(events)-1]
		if exit.name != "exit" || exit.data["exitCode"] != float64(0) || exit.data["status"] != "exited" {
			t.Fatalf("exit: %#v", exit)
		}
		var stdout strings.Builder
		for _, e := range events {
			if e.name == "output" && e.data["stream"] == "stdout" {
				stdout.WriteString(e.data["text"].(string))
			}
		}
		if !strings.Contains(stdout.String(), prompts.AutonomyContract) {
			t.Fatalf("stdout: %q", stdout.String())
		}

		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 1 {
			t.Fatalf("%d spawns", len(calls))
		}
		if calls[0].name != exe || !reflect.DeepEqual(calls[0].args, []string{cliMarker, "contract"}) || calls[0].opts.Dir != repo {
			t.Fatalf("call: %#v", calls[0])
		}
	})
}

func TestPanelJobsCatalogHelp(t *testing.T) {
	t.Run("serves the dangerous autopilot command with the CLI help for its initial plan", func(t *testing.T) {
		spawner := func(string, []string, panel.SpawnOptions) (panel.Process, error) {
			t.Fatal("nothing should be spawned")
			return nil, nil
		}
		s := startPanel(t, panel.ServerOptions{Cwd: t.TempDir(), CLI: panel.CliInvocation{Path: "kalfa-node"}, Spawner: spawner})
		status, body := request(t, s, "GET", "/api/commands", "")
		if status != 200 {
			t.Fatalf("status %d", status)
		}
		var auto map[string]any
		for _, c := range body["commands"].([]any) {
			if c.(map[string]any)["id"] == "auto" {
				auto = c.(map[string]any)
			}
		}
		var planHelp string
		for _, c := range cli.CommandTree() {
			if reflect.DeepEqual(c.Path, []string{"auto"}) {
				for _, o := range c.Options {
					if o.Long == "--plan" {
						planHelp = o.Description
					}
				}
			}
		}
		if auto == nil || auto["dangerous"] != true {
			t.Fatalf("auto: %v", auto)
		}
		var help any
		for _, o := range auto["options"].([]any) {
			if o.(map[string]any)["flag"] == "--plan" {
				help = o.(map[string]any)["help"]
			}
		}
		if planHelp == "" || help != planHelp {
			t.Fatalf("--plan help %q, CLI says %q", help, planHelp)
		}
	})
}
