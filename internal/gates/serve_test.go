package gates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

// serveHelper is the "serve" helper. The server and the gate command share
// one environment, so the first argument is the role:
//
//	listen <port> [<ms>]          serve; /, for the first <ms>, answers 503
//	chatty                        print 60 lines and never listen
//	quit <code>                   print a line and exit
//	get <url> [fail|hang|touch f] request url and print PORT and KALFA_PORT
//	env <text>                    print text, PORT and KALFA_PORT
func serveHelper(args []string) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "listen":
		var warmup time.Duration
		if len(args) > 2 {
			ms, err := strconv.Atoi(args[2])
			if err != nil {
				return 2
			}
			warmup = time.Duration(ms) * time.Millisecond
		}
		started := time.Now()
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/moved":
				http.Redirect(w, r, "/broken", http.StatusFound)
			case r.URL.Path == "/missing":
				http.NotFound(w, r)
			case r.URL.Path == "/broken" || time.Since(started) < warmup:
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				fmt.Fprint(w, "hello from the server")
			}
		})
		l, err := net.Listen("tcp", "127.0.0.1:"+args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Println(os.Getpid())
		fmt.Fprintf(os.Stderr, "serving PORT=%s KALFA_PORT=%s\n", os.Getenv("PORT"), os.Getenv("KALFA_PORT"))
		fmt.Println("after stderr")
		_ = http.Serve(l, mux)
		return 2
	case "chatty":
		for i := 1; i <= 60; i++ {
			fmt.Printf("line-%03d\n", i)
		}
		time.Sleep(60 * time.Second)
		return 0
	case "quit":
		code, err := strconv.Atoi(args[1])
		if err != nil {
			return 2
		}
		fmt.Println("no config found")
		return code
	case "get":
		res, err := http.Get(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		fmt.Printf("%s\nPORT=%s KALFA_PORT=%s\n", body, os.Getenv("PORT"), os.Getenv("KALFA_PORT"))
		if len(args) > 2 {
			switch args[2] {
			case "fail":
				return 7
			case "hang":
				time.Sleep(60 * time.Second)
			case "touch":
				if err := os.WriteFile(args[3], []byte("x"), 0o644); err != nil {
					return 2
				}
			}
		}
		return 0
	case "env":
		fmt.Printf("%s PORT=%s KALFA_PORT=%s\n", args[1], os.Getenv("PORT"), os.Getenv("KALFA_PORT"))
		return 0
	}
	return 2
}

const pageURL = "http://127.0.0.1:{port}/"

// serveGate is a gate whose server runs the helper role in server and whose
// command requests the page.
func serveGate(t *testing.T, server, extra string) config.Gate {
	t.Helper()
	t.Setenv(helperEnv, "serve")
	return gate(func(g *config.Gate) {
		g.Run = strings.TrimSpace(bin() + " get " + pageURL + " " + extra)
		g.TimeoutMs = 30_000
		g.Serve = &config.GateServe{Run: bin() + " " + server, ReadyURL: pageURL, ReadyTimeoutMs: 30_000}
	})
}

// serveWatch records what the observer of a serve gate is told.
type serveWatch struct {
	onServer func(log string)
	onOutput func(output string)

	mu      sync.Mutex
	log     string
	output  string
	events  []string
	started config.Gate
	result  types.GateResult
}

func (w *serveWatch) event(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, name)
}

func (w *serveWatch) observer() *GateObserver {
	return &GateObserver{
		OnStart: func(g config.Gate) {
			w.event("start")
			w.started = g
		},
		OnOutput: func(_ config.Gate, _, chunk string) {
			w.output += chunk
			if w.onOutput != nil {
				w.onOutput(w.output)
			}
		},
		ServeLog: func(config.Gate) *Sink {
			w.event("open")
			return &Sink{
				Path: "logs/serve.log",
				Write: func(chunk string) {
					w.mu.Lock()
					w.log += chunk
					log := w.log
					w.mu.Unlock()
					if w.onServer != nil {
						w.onServer(log)
					}
				},
				Close: func() { w.event("close") },
			}
		},
		OnFinish: func(r types.GateResult) {
			w.event("finish")
			w.result = r
		},
	}
}

// serverGone checks that the server whose pid is in the log is not running.
func (w *serveWatch) serverGone(t *testing.T) {
	t.Helper()
	pid, ok := pidIn(w.log)
	if !ok {
		t.Fatalf("no pid in the server's output %q", w.log)
	}
	defer killPid(pid)
	if !settleDeath(pid) {
		t.Errorf("server %d outlived the gate", pid)
	}
}

var portInRun = regexp.MustCompile(`127\.0\.0\.1:(\d+)/`)

func TestServeGateReachesItsServer(t *testing.T) {
	t.Setenv("PORT", "1")
	t.Setenv("KALFA_PORT", "2")
	g := serveGate(t, "listen {port}", "")
	w := &serveWatch{}
	result := RunGate(context.Background(), g, cwd(t), w.observer())
	if !result.Ok || result.ExitCode != 0 || !strings.Contains(result.Output, "hello from the server") {
		t.Fatalf("result = %+v", result)
	}
	m := portInRun.FindStringSubmatch(*result.Command)
	if m == nil {
		t.Fatalf("command = %q, want the real port", *result.Command)
	}
	port := m[1]
	if want := strings.ReplaceAll(g.Run, "{port}", port); *result.Command != want || w.started.Run != want {
		t.Errorf("command = %q, OnStart = %q, want %q", *result.Command, w.started.Run, want)
	}
	if want := "http://127.0.0.1:" + port + "/"; w.started.Serve.ReadyURL != want {
		t.Errorf("ready url = %q, want %q", w.started.Serve.ReadyURL, want)
	}
	if g.Serve.ReadyURL != pageURL || !strings.Contains(g.Serve.Run, "{port}") {
		t.Errorf("the caller's gate was changed: %+v", g.Serve)
	}
	env := "PORT=" + port + " KALFA_PORT=" + port + "\n"
	if !strings.Contains(result.Output+"\n", "\n"+env) {
		t.Errorf("gate output = %q, want %q", result.Output, env)
	}
	// Both streams, in the order they were written.
	if !strings.HasSuffix(w.log, "\nserving "+env+"after stderr\n") {
		t.Errorf("server log = %q", w.log)
	}
	if result.ServeLogPath == nil || *result.ServeLogPath != "logs/serve.log" || w.result.ServeLogPath == nil {
		t.Errorf("serveLogPath = %v", result.ServeLogPath)
	}
	wantStrings(t, "events", w.events, "open", "start", "close", "finish")
	w.serverGone(t)
	if len(servePorts.held) != 0 {
		t.Errorf("ports still held: %v", servePorts.held)
	}
}

func TestGateWithoutServeKeepsThePortText(t *testing.T) {
	t.Setenv(helperEnv, "serve")
	t.Setenv("PORT", "outer")
	t.Setenv("KALFA_PORT", "outer2")
	run := bin() + " env {port}"
	w := &serveWatch{}
	result := RunGate(context.Background(), gate(func(g *config.Gate) { g.Run = run }), cwd(t), w.observer())
	if !result.Ok || result.Output != "{port} PORT=outer KALFA_PORT=outer2" || *result.Command != run {
		t.Errorf("result = %+v", result)
	}
	if result.ServeLogPath != nil {
		t.Errorf("serveLogPath = %q", *result.ServeLogPath)
	}
	wantStrings(t, "events", w.events, "start", "finish")
}

func TestParallelServeGatesGetDifferentPorts(t *testing.T) {
	g := serveGate(t, "listen {port}", "")
	var both, done sync.WaitGroup
	both.Add(2)
	results := make([]types.GateResult, 2)
	for i := range results {
		done.Add(1)
		go func() {
			defer done.Done()
			// Neither goes on before both have their port.
			obs := &GateObserver{OnStart: func(config.Gate) { both.Done(); both.Wait() }}
			results[i] = RunGate(context.Background(), g, ".", obs)
		}()
	}
	done.Wait()
	for _, r := range results {
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
	}
	if *results[0].Command == *results[1].Command {
		t.Errorf("both ran %q", *results[0].Command)
	}
}

type fakeListener struct{ port int }

func (l fakeListener) Accept() (net.Conn, error) { return nil, errors.New("not listening") }
func (l fakeListener) Close() error              { return nil }
func (l fakeListener) Addr() net.Addr            { return &net.TCPAddr{Port: l.port} }

func TestPortSetPicksAgainWhenThePortIsHeld(t *testing.T) {
	offers := []int{7, 7, 7, 8, 7}
	set := &portSet{listen: func() (net.Listener, error) {
		if len(offers) == 0 {
			return nil, errors.New("no ports")
		}
		l := fakeListener{offers[0]}
		offers = offers[1:]
		return l, nil
	}}
	first, release, err := set.take()
	if err != nil || first != 7 {
		t.Fatalf("take = %d, %v", first, err)
	}
	if second, _, err := set.take(); err != nil || second != 8 {
		t.Errorf("take = %d, %v, want 8", second, err)
	}
	release()
	if third, _, err := set.take(); err != nil || third != 7 {
		t.Errorf("take = %d, %v, want the released 7", third, err)
	}
	if _, _, err := set.take(); err == nil {
		t.Error("want the listen error")
	}
}

func TestServerIsGoneHoweverTheGateEnds(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		w := &serveWatch{}
		result := RunGate(context.Background(), serveGate(t, "listen {port}", "fail"), cwd(t), w.observer())
		if result.Ok || result.ExitCode != 7 {
			t.Errorf("result = %+v", result)
		}
		w.serverGone(t)
	})
	t.Run("gate timeout", func(t *testing.T) {
		g := serveGate(t, "listen {port}", "hang")
		g.TimeoutMs = 1500
		w := &serveWatch{}
		result := RunGate(context.Background(), g, cwd(t), w.observer())
		if result.Ok || !strings.Contains(result.Output, "timed out after 1500ms") {
			t.Errorf("result = %+v", result)
		}
		w.serverGone(t)
	})
	t.Run("cancelled while the gate command runs", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := &serveWatch{onOutput: func(output string) {
			if strings.Contains(output, "KALFA_PORT=") {
				cancel()
			}
		}}
		result := RunGate(ctx, serveGate(t, "listen {port}", "hang"), cwd(t), w.observer())
		if result.Ok || !strings.HasPrefix(result.Output, "Gate \"g\" was aborted.\n") || !strings.Contains(result.Output, "hello") {
			t.Errorf("result = %+v", result)
		}
		w.serverGone(t)
	})
	t.Run("cancelled while the server gets ready", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := &serveWatch{onServer: func(log string) {
			if strings.Contains(log, "after stderr") {
				cancel()
			}
		}}
		result := RunGate(ctx, serveGate(t, "listen {port} 600000", ""), cwd(t), w.observer())
		if result.Ok || result.ExitCode != -1 || !strings.HasPrefix(result.Output, "Gate \"g\" was aborted.\n") || w.output != "" {
			t.Errorf("result = %+v, gate output %q", result, w.output)
		}
		w.serverGone(t)
	})
	t.Run("cancelled before the server starts", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w := &serveWatch{}
		result := RunGate(ctx, serveGate(t, "listen {port}", ""), cwd(t), w.observer())
		if result.Ok || result.Output != "Gate \"g\" was aborted." || w.log != "" {
			t.Errorf("result = %+v, log %q", result, w.log)
		}
		wantStrings(t, "events", w.events, "open", "start", "close", "finish")
	})
}

func TestServerThatNeverGetsReady(t *testing.T) {
	marker := filepath.Join(tempDir(t, "kalfa-serve-"), "ran")
	g := serveGate(t, "listen {port} 600000", `touch "`+marker+`"`)
	g.Serve.ReadyTimeoutMs = 3000
	w := &serveWatch{}
	result := RunGate(context.Background(), g, cwd(t), w.observer())
	want := "server never became ready: " + w.started.Serve.ReadyURL + " gave no answer below 500 within 3000ms\nlast 50 lines of its output:\n"
	if result.Ok || result.ExitCode != -1 || !strings.HasPrefix(result.Output, want) {
		t.Errorf("result = %+v, want output %q", result, want)
	}
	if result.DurationMs < 3000 {
		t.Errorf("durationMs = %v leaves out the wait", result.DurationMs)
	}
	if _, err := os.Stat(marker); err == nil || w.output != "" {
		t.Error("the gate command ran")
	}
	wantStrings(t, "events", w.events, "open", "start", "close", "finish")
	w.serverGone(t)
}

func TestNotReadyReportsTheLastLines(t *testing.T) {
	g := serveGate(t, "chatty", "")
	g.Serve.ReadyTimeoutMs = 3000
	first := regexp.MustCompile(`^server never became ready: http://127\.0\.0\.1:\d+/ gave no answer below 500 within 3000ms\nlast 50 lines of its output:\n`)
	result := RunGate(context.Background(), g, cwd(t), nil)
	head := first.FindString(result.Output)
	if head == "" {
		t.Fatalf("output = %q", result.Output)
	}
	lines := strings.Split(strings.TrimPrefix(result.Output, head), "\n")
	if len(lines) != 50 || lines[0] != "line-011" || lines[49] != "line-060" {
		t.Errorf("tail is %d lines: %q", len(lines), lines)
	}

	g.MaxOutputChars = 20
	result = RunGate(context.Background(), g, cwd(t), nil)
	if first.FindString(result.Output) == "" || !strings.HasSuffix(result.Output, "line-059\nline-060") {
		t.Errorf("trimmed output = %q", result.Output)
	}
	if strings.Contains(result.Output, "line-050") || result.Truncated == nil || !*result.Truncated {
		t.Errorf("not trimmed: %+v", result)
	}
}

func TestServerThatExitsBeforeItIsReady(t *testing.T) {
	check := func(t *testing.T, g config.Gate) {
		t.Helper()
		started := time.Now()
		w := &serveWatch{}
		result := RunGate(context.Background(), g, cwd(t), w.observer())
		want := "server never became ready: it exited with code 9 before " + w.started.Serve.ReadyURL +
			" answered\nlast 50 lines of its output:\nno config found"
		if result.Ok || result.ExitCode != -1 || result.Output != want || w.output != "" {
			t.Errorf("result = %+v, want output %q", result, want)
		}
		if took := time.Since(started); took > 20*time.Second {
			t.Errorf("reported after %v", took)
		}
	}
	t.Run("is reported at once", func(t *testing.T) {
		g := serveGate(t, "quit 9", "")
		g.Serve.ReadyTimeoutMs = 60_000
		check(t, g)
	})
	t.Run("also while a request is pending, and when something else answers", func(t *testing.T) {
		// Answers only once the server's exit has ended the request.
		other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
		defer other.Close()
		g := serveGate(t, "quit 9", "")
		g.Serve.ReadyURL = other.URL
		g.Serve.ReadyTimeoutMs = 60_000
		check(t, g)
	})
	t.Run("an answer after the exit is another process's", func(t *testing.T) {
		other := httptest.NewServer(http.NotFoundHandler())
		defer other.Close()
		t.Setenv(helperEnv, "serve")
		s, err := startServer(bin()+" quit 9", cwd(t), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.stop()
		<-s.exited
		g := gate(func(g *config.Gate) { g.Serve = &config.GateServe{ReadyURL: other.URL, ReadyTimeoutMs: 60_000} })
		// Both are true at once here, so whichever is seen first must not matter.
		for range 20 {
			if got := s.waitReady(context.Background(), g); !strings.Contains(got, "exited with code 9") {
				t.Fatalf("waitReady = %q", got)
			}
		}
	})
}

func TestAnyAnswerBelow500IsReady(t *testing.T) {
	// /moved leads to a 503, so following it would never be ready.
	for _, path := range []string{"missing", "moved"} {
		t.Run(path, func(t *testing.T) {
			g := serveGate(t, "listen {port}", "")
			g.Serve.ReadyURL = pageURL + path
			g.Serve.ReadyTimeoutMs = 15_000
			if result := RunGate(context.Background(), g, cwd(t), nil); !result.Ok {
				t.Errorf("result = %+v", result)
			}
		})
	}
}

func TestReadyWaitIsNotPartOfTheGateTimeout(t *testing.T) {
	g := serveGate(t, "listen {port} 4000", "")
	g.TimeoutMs = 3500
	result := RunGate(context.Background(), g, cwd(t), nil)
	if !result.Ok || result.DurationMs < 4000 {
		t.Errorf("result = %+v, want a pass of at least 4000ms", result)
	}
}

func TestServerThatCannotStart(t *testing.T) {
	g := serveGate(t, "listen {port}", "")
	w := &serveWatch{}
	result := RunGate(context.Background(), g, filepath.Join(tempDir(t, "kalfa-serve-"), "none"), w.observer())
	if result.Ok || result.ExitCode != -1 || !strings.HasPrefix(result.Output, "server could not be started: ") {
		t.Errorf("result = %+v", result)
	}
	wantStrings(t, "events", w.events, "open", "start", "close", "finish")
}

func TestServeGateOutputsAreCollectedAfterTheServerIsGone(t *testing.T) {
	dir := tempDir(t, "kalfa-serve-")
	g := serveGate(t, "listen {port}", "touch shot.png")
	g.Outputs = []string{"*.png"}
	w := &serveWatch{}
	obs := w.observer()
	saved := 0
	obs.SaveOutput = func(_ config.Gate, rel, _ string) (string, error) {
		saved++
		w.serverGone(t)
		return "saved/" + rel, nil
	}
	result := RunGate(context.Background(), g, dir, obs)
	if !result.Ok || saved != 1 {
		t.Errorf("result = %+v, saved %d", result, saved)
	}
	wantStrings(t, "outputs", result.Outputs, "saved/shot.png")
	wantGone(t, dir, "shot.png")
}

func TestServeOutputTailIsBounded(t *testing.T) {
	o := &serveOutput{}
	for range 1000 {
		o.take("", strings.Repeat("é", 1000))
	}
	if len(o.line) > serveLineBytes || strings.Trim(o.tail(), "é") != "" {
		t.Errorf("an unfinished line keeps %d bytes", len(o.line))
	}
	o.take("", "end\r\nnext")
	if got := o.tail(); !strings.HasSuffix(got, "éend\nnext") {
		t.Errorf("tail ends %q", got[len(got)-20:])
	}
}

func TestWithPortAndHoldPort(t *testing.T) {
	served := gate(func(g *config.Gate) {
		g.Run = "snap {port} {port}"
		g.Serve = &config.GateServe{Run: "dev {port}", ReadyURL: pageURL}
	})
	got := WithPort(served, 4123)
	if got.Run != "snap 4123 4123" || got.Serve.Run != "dev 4123" || got.Serve.ReadyURL != "http://127.0.0.1:4123/" {
		t.Errorf("gate = %+v, serve = %+v", got, got.Serve)
	}
	if served.Serve.Run != "dev {port}" {
		t.Error("the caller's gate was changed")
	}
	if plain := WithPort(gate(func(g *config.Gate) { g.Run = "echo {port}" }), 1); plain.Run != "echo {port}" {
		t.Errorf("run = %q", plain.Run)
	}

	port, release, err := HoldPort()
	if err != nil {
		t.Fatal(err)
	}
	held := func() bool {
		servePorts.mu.Lock()
		defer servePorts.mu.Unlock()
		return servePorts.held[port]
	}
	if !held() {
		t.Error("the port is not held")
	}
	release()
	if held() {
		t.Error("the port is still held")
	}
}
