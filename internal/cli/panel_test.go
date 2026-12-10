package cli

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/panel"
)

// The port of the 'kalfa panel' describe of tests/panel-server.test.ts,
// driven through cli.Run with a cancellable context and a fake
// NotifySignals. The TypeScript's POSIX-only real-SIGINT case is covered by
// the relayed interrupt below.

var panelURLLine = regexp.MustCompile(`^kalfa panel  (http://127\.0\.0\.1:(\d+)/\?token=(\S+))\n`)

// startPanelCLI runs `kalfa panel --port 0` in cwd in the background and
// waits for its URL line. It returns the stdout and stderr buffers, the
// relayed signal channel, the exit code channel and the URL match.
func startPanelCLI(t *testing.T, ctx context.Context, cwd string) (*syncBuffer, *syncBuffer, chan<- os.Signal, <-chan int, []string) {
	t.Helper()
	out, errOut := &syncBuffer{}, &syncBuffer{}
	registered := make(chan chan<- os.Signal, 1)
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, []string{"panel", "--port", "0"}, Env{
			Cwd:    cwd,
			Stdin:  strings.NewReader(""),
			Stdout: out,
			Stderr: errOut,
			NotifySignals: func(c chan<- os.Signal) func() {
				registered <- c
				return func() {}
			},
		})
	}()
	var signals chan<- os.Signal
	select {
	case signals = <-registered:
	case code := <-done:
		t.Fatalf("panel exited %d before relaying signals: %q %q", code, out.String(), errOut.String())
	case <-time.After(10 * time.Second):
		t.Fatal("panel never relayed signals")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if m := panelURLLine.FindStringSubmatch(out.String()); m != nil {
			return out, errOut, signals, done, m
		}
		if time.Now().After(deadline) {
			t.Fatalf("no URL line: %q %q", out.String(), errOut.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitExit(t *testing.T, done <-chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("panel did not stop")
		return -1
	}
}

func TestPanelCommand(t *testing.T) {
	t.Run("listens on 127.0.0.1, prints the URL with its token, answers ping, and returns 0 when stopped", func(t *testing.T) {
		cwd := gitRepo(t)
		out, errOut, signals, done, m := startPanelCLI(t, context.Background(), cwd)
		printed := out.String()
		if !strings.Contains(printed, "Ctrl-C stops the panel. It does not stop a run.\n") {
			t.Errorf("no Ctrl-C line in %q", printed)
		}
		if errOut.String() != "" {
			t.Errorf("stderr %q", errOut.String())
		}
		port, token := m[2], m[3]
		if n, _ := strconv.Atoi(port); n == 0 {
			t.Errorf("port %q", port)
		}
		decoded, err := url.QueryUnescape(token)
		if err != nil {
			t.Fatal(err)
		}

		req, _ := http.NewRequest("GET", "http://127.0.0.1:"+port+"/api/ping", nil)
		req.Header.Set("x-kalfa-token", decoded)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var body any
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"ok": true, "version": Version, "cwd": cwd}
		if res.StatusCode != 200 || !reflect.DeepEqual(body, want) {
			t.Errorf("ping: %d %v, want 200 %v", res.StatusCode, body, want)
		}

		signals <- os.Interrupt
		if code := waitExit(t, done); code != 0 {
			t.Errorf("exit code %d, want 0", code)
		}
		if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second); err == nil {
			conn.Close()
			t.Error("the panel still accepts connections after it stopped")
		}
	})

	t.Run("returns 0 when its context is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, _, _, done, _ := startPanelCLI(t, ctx, gitRepo(t))
		cancel()
		if code := waitExit(t, done); code != 0 {
			t.Errorf("exit code %d, want 0", code)
		}
	})

	t.Run("refuses to start outside a git repository", func(t *testing.T) {
		stdout, stderr, code := runPanelIn(t, t.TempDir(), "panel", "--port", "0")
		want := "kalfa: not a git repository — run the panel from inside the repo you want to watch\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q and 1", stdout, stderr, code, want)
		}
	})

	t.Run("fails on a port in use, naming the port and suggesting --port", func(t *testing.T) {
		cwd := gitRepo(t)
		blocker := panel.NewServer(panel.ServerOptions{Cwd: cwd})
		port, err := blocker.Listen()
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Close()
		stdout, stderr, code := runPanelIn(t, cwd, "panel", "--port", strconv.Itoa(port))
		want := "kalfa: port " + strconv.Itoa(port) + " is already in use — pick another with --port <n>, or --port 0 for any free port\n"
		if stdout != "" || stderr != want || code != 1 {
			t.Errorf("got %q %q %d, want stderr %q and 1", stdout, stderr, code, want)
		}
	})

	t.Run("refuses a port that is not a number from 0 to 65535", func(t *testing.T) {
		cwd := gitRepo(t)
		for _, port := range []string{"abc", "-1", "65536", "70000", "1.5"} {
			args := []string{"panel", "--port", port}
			if strings.HasPrefix(port, "-") {
				args = []string{"panel", "--port=" + port}
			}
			stdout, stderr, code := runPanelIn(t, cwd, args...)
			want := `kalfa: --port must be a whole number from 0 to 65535, not "` + port + "\"\n"
			if stdout != "" || stderr != want || code != 1 {
				t.Errorf("%s: got %q %q %d, want stderr %q and 1", port, stdout, stderr, code, want)
			}
		}
	})
}

// runPanelIn is `kalfa <args>` in cwd with an already-cancelled context, so a
// panel that did start would stop at once rather than hang the test.
func runPanelIn(t *testing.T, cwd string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, errOut := &syncBuffer{}, &syncBuffer{}
	code := Run(ctx, args, Env{
		Cwd:           cwd,
		Stdin:         strings.NewReader(""),
		Stdout:        out,
		Stderr:        errOut,
		NotifySignals: func(chan<- os.Signal) func() { return func() {} },
	})
	return out.String(), errOut.String(), code
}
