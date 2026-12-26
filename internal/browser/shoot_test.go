package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// helperEnv selects what the re-executed test binary does as the browser
// instead of running the tests; recordEnv is the file it records its start in.
const (
	helperEnv = "KALFA_BROWSER_TEST_HELPER"
	recordEnv = "KALFA_BROWSER_TEST_RECORD"
)

// testBinary is os.Args[0] made absolute, so that a test that changes the
// working directory still finds it.
var testBinary string

func TestMain(m *testing.M) {
	// Dispatched before m.Run, so the browser's flags never reach the
	// testing flag parser.
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	os.Exit(m.Run())
}

// record is what the stub browser was started with.
type record struct {
	Args []string
	// Profile is whether its --user-data-dir was a directory, and Stale
	// whether a file was already at its --screenshot.
	Profile, Stale bool
}

func flagValue(args []string, name string) string {
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, name+"="); ok {
			return value
		}
	}
	return ""
}

func runHelper(mode string) int {
	r := record{Args: os.Args[1:]}
	out := flagValue(r.Args, "--screenshot")
	info, err := os.Stat(flagValue(r.Args, "--user-data-dir"))
	r.Profile = err == nil && info.IsDir()
	_, err = os.Stat(out)
	r.Stale = err == nil
	write := func(text string) {
		if err := os.WriteFile(out, []byte(text), 0o666); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(9)
		}
	}
	switch mode {
	case "ok", "fail", "hang":
		write("image")
	case "empty":
		write("")
	}
	// After the image, so that a test that saw the record knows it is there.
	data, err := json.Marshal(r)
	if err != nil || os.WriteFile(os.Getenv(recordEnv), data, 0o666) != nil {
		return 9
	}
	switch mode {
	case "fail":
		fmt.Fprint(os.Stderr, "FIRST"+strings.Repeat("x", 5000)+" GPU process crashed\n")
		return 3
	case "hang":
		fmt.Fprintln(os.Stderr, "still loading")
		time.Sleep(60 * time.Second)
	case "nofile", "empty":
		fmt.Fprintln(os.Stderr, "nothing to draw")
	}
	return 0
}

// stub is a browser that behaves as mode says.
type stub struct {
	Browser
	recordFile string
}

func newStub(t *testing.T, mode string) stub {
	t.Helper()
	s := stub{Browser{Name: "Stub", Path: testBinary}, filepath.Join(t.TempDir(), "record.json")}
	t.Setenv(helperEnv, mode)
	t.Setenv(recordEnv, s.recordFile)
	return s
}

func (s stub) started() bool {
	_, err := os.Stat(s.recordFile)
	return err == nil
}

func (s stub) record(t *testing.T) record {
	t.Helper()
	data, err := os.ReadFile(s.recordFile)
	if err != nil {
		t.Fatal(err)
	}
	var r record
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// server is a page that answers status.
func server(t *testing.T, status int) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	t.Cleanup(s.Close)
	return s.URL
}

// staleFile is an output path with an image of an earlier shot.
func staleFile(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "page.png")
	if err := os.WriteFile(out, []byte("stale"), 0o666); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there (%v)", path, err)
	}
}

func shorten(t *testing.T, limit *time.Duration, to time.Duration) {
	t.Helper()
	old := *limit
	*limit = to
	t.Cleanup(func() { *limit = old })
}

func TestShootArguments(t *testing.T) {
	for _, tc := range []struct {
		wait   time.Duration
		budget []string
	}{
		{0, nil},
		{1500 * time.Millisecond, []string{"--virtual-time-budget=1500"}},
		{time.Microsecond, []string{"--virtual-time-budget=1"}},
	} {
		b := newStub(t, "ok")
		dir := t.TempDir()
		t.Chdir(dir)
		// The working directory as the process sees it: a temporary
		// directory can be behind a symlink.
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		page := server(t, 200) + "/review?a=1&b=2"
		err = Shoot(context.Background(), b.Browser, Options{URL: page, Out: "shots/new/a b.png", Width: 1280, Height: 800, Wait: tc.wait})
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(cwd, "shots", "new", "a b.png")
		if data, err := os.ReadFile(out); err != nil || string(data) != "image" {
			t.Errorf("screenshot = %q, %v", data, err)
		}
		r := b.record(t)
		profile := flagValue(r.Args, "--user-data-dir")
		want := append([]string{
			"--headless=new", "--screenshot=" + out, "--window-size=1280,800", "--hide-scrollbars",
			"--no-first-run", "--no-default-browser-check", "--user-data-dir=" + profile,
		}, tc.budget...)
		want = append(want, page)
		if !reflect.DeepEqual(r.Args, want) {
			t.Errorf("arguments:\n%q\nwant\n%q", r.Args, want)
		}
		if !r.Profile || !filepath.IsAbs(profile) {
			t.Errorf("the profile %q was not a directory while the browser ran", profile)
		}
		wantNoFile(t, profile)
	}
}

func TestShootReplacesStaleFile(t *testing.T) {
	b := newStub(t, "ok")
	out := staleFile(t)
	if err := Shoot(context.Background(), b.Browser, Options{URL: server(t, 204), Out: out, Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
	if b.record(t).Stale {
		t.Error("the browser found the old file")
	}
	if data, _ := os.ReadFile(out); string(data) != "image" {
		t.Errorf("screenshot = %q", data)
	}
}

// What is wrong before the browser starts: it never does, and the file of an
// earlier shot is gone.
func TestShootStartsNoBrowser(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	redirect := httptest.NewServer(http.RedirectHandler(server(t, 404), http.StatusFound))
	defer redirect.Close()
	missing := url.URL{Scheme: "file", Path: "/no/such/page.html"}
	done, cancel := context.WithCancel(context.Background())
	cancel()

	for _, tc := range []struct {
		name, url, want string
		ctx             context.Context
		width           int
	}{
		{"status 500", server(t, 500), "the page did not load: ", context.Background(), 1},
		{"status 400", server(t, 400), "400 Bad Request", context.Background(), 1},
		{"redirect to 404", redirect.URL, "404 Not Found", context.Background(), 1},
		{"closed port", closed.URL, "the page did not load: ", context.Background(), 1},
		{"missing file", missing.String(), "the page did not load: ", context.Background(), 1},
		{"other scheme", "chrome://version", "only http, https and file", context.Background(), 1},
		{"no scheme", "index.html", "only http, https and file", context.Background(), 1},
		{"no size", server(t, 200), "0x1 is not positive", context.Background(), 0},
		{"cancelled", fileURL(t), "cancelled", done, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newStub(t, "ok")
			out := staleFile(t)
			err := Shoot(tc.ctx, b.Browser, Options{URL: tc.url, Out: out, Width: tc.width, Height: 1})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v; want %q", err, tc.want)
			}
			if b.started() {
				t.Error("the browser was started")
			}
			wantNoFile(t, out)
		})
	}
}

// fileURL is the URL of a page on disk whose name needs escaping.
func fileURL(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "my page.html")
	if err := os.WriteFile(path, []byte("<p>"), 0o666); err != nil {
		t.Fatal(err)
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestShootFileURL(t *testing.T) {
	b := newStub(t, "ok")
	page := fileURL(t)
	out := filepath.Join(t.TempDir(), "page.png")
	if err := Shoot(context.Background(), b.Browser, Options{URL: page, Out: out, Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
	if args := b.record(t).Args; args[len(args)-1] != page {
		t.Errorf("last argument = %q; want %q", args[len(args)-1], page)
	}
}

// ADR 0367: a server that answers only a browser's kind of request.
func TestShootAsksLikeABrowser(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "text/html") {
			w.WriteHeader(404)
		} else if _, err := r.Cookie("seen"); err != nil {
			http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1"})
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
		}
	}))
	defer s.Close()
	b := newStub(t, "ok")
	if err := Shoot(context.Background(), b.Browser, Options{URL: s.URL, Out: filepath.Join(t.TempDir(), "p.png"), Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestShootPageTimeout(t *testing.T) {
	shorten(t, &pageTimeout, 200*time.Millisecond)
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer s.Close()
	defer close(release)
	b := newStub(t, "ok")
	err := Shoot(context.Background(), b.Browser, Options{URL: s.URL, Out: staleFile(t), Width: 1, Height: 1})
	if err == nil || !strings.Contains(err.Error(), "the page did not load") || b.started() {
		t.Errorf("error = %v, started %v", err, b.started())
	}
}

func TestShootBrowserFails(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want []string
	}{
		{"fail", []string{"exit status 3", "GPU process crashed"}},
		{"nofile", []string{"wrote no screenshot", "nothing to draw"}},
		{"empty", []string{"screenshot is empty", "nothing to draw"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			b := newStub(t, tc.mode)
			out := staleFile(t)
			err := Shoot(context.Background(), b.Browser, Options{URL: server(t, 200), Out: out, Width: 1, Height: 1})
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v; want %q", err, want)
				}
			}
			if len(err.Error()) > stderrLimit+200 || strings.Contains(err.Error(), "FIRST") {
				t.Errorf("stderr was not cut: %d bytes", len(err.Error()))
			}
			wantNoFile(t, out)
			wantNoFile(t, flagValue(b.record(t).Args, "--user-data-dir"))
		})
	}

	b := Browser{Name: "Gone", Path: filepath.Join(t.TempDir(), "gone.exe")}
	out := staleFile(t)
	err := Shoot(context.Background(), b, Options{URL: server(t, 200), Out: out, Width: 1, Height: 1})
	if err == nil || !strings.Contains(err.Error(), "Gone did not start") {
		t.Errorf("error = %v", err)
	}
	wantNoFile(t, out)
}

func TestShootTimeout(t *testing.T) {
	// Long enough that the stub has written its image when it is killed.
	shorten(t, &browserTimeout, 3*time.Second)
	b := newStub(t, "hang")
	out := staleFile(t)
	start := time.Now()
	err := Shoot(context.Background(), b.Browser, Options{URL: server(t, 200), Out: out, Width: 1, Height: 1, Wait: 100 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out after 3.1s") || !strings.Contains(err.Error(), "still loading") {
		t.Errorf("error = %v", err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("took %s", took)
	}
	if !b.started() {
		t.Error("the browser was killed before it ran")
	}
	wantNoFile(t, out)
}

func TestShootCancelled(t *testing.T) {
	b := newStub(t, "hang")
	out := staleFile(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for !b.started() && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	err := Shoot(ctx, b.Browser, Options{URL: server(t, 200), Out: out, Width: 1, Height: 1})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("took %s", took)
	}
	wantNoFile(t, out)
}

func TestShootOutputIsADirectory(t *testing.T) {
	b := newStub(t, "ok")
	dir := t.TempDir()
	for _, out := range []string{dir, ""} {
		if err := Shoot(context.Background(), b.Browser, Options{URL: server(t, 200), Out: out, Width: 1, Height: 1}); err == nil {
			t.Errorf("no error for %q", out)
		}
	}
	if _, err := os.Stat(dir); err != nil || b.started() {
		t.Errorf("directory: %v, started %v", err, b.started())
	}
}

// ADR 0366: cmd.exe would run what follows the & as a command.
func TestShootBatchFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("batch files are a Windows matter")
	}
	b := newStub(t, "ok")
	wrapper := filepath.Join(t.TempDir(), "wrap.cmd")
	if err := os.WriteFile(wrapper, []byte(`@"`+b.Path+`" %*`+"\r\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "p.png")
	opts := Options{URL: server(t, 200) + "/?a=1&b=2", Out: out, Width: 2, Height: 1}
	err := Shoot(context.Background(), Browser{Name: "wrap", Path: wrapper}, opts)
	if err == nil || !strings.Contains(err.Error(), "batch file") || b.started() {
		t.Errorf("error = %v, started %v", err, b.started())
	}
	opts.URL = server(t, 200) + "/?a=1"
	if err := Shoot(context.Background(), Browser{Name: "wrap", Path: wrapper}, opts); err != nil {
		t.Fatal(err)
	}
	args := b.record(t).Args
	if flagValue(args, "--window-size") != "2,1" || args[len(args)-1] != opts.URL {
		t.Errorf("arguments = %q", args)
	}
}
