package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/browser"
)

const (
	// The file the stub browser writes its arguments to, one per line.
	snapRecordEnv = "KALFA_CLI_SNAP_RECORD"
	// When set, the stub browser fails with this on stderr.
	snapFailEnv = "KALFA_CLI_SNAP_FAIL"
)

// runSnapBrowser is the stub browser: it writes an image to --screenshot.
func runSnapBrowser() int {
	if err := os.WriteFile(os.Getenv(snapRecordEnv), []byte(strings.Join(os.Args[1:], "\n")), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 9
	}
	if text := os.Getenv(snapFailEnv); text != "" {
		fmt.Fprintln(os.Stderr, text)
		return 3
	}
	for _, arg := range os.Args[1:] {
		if out, ok := strings.CutPrefix(arg, "--screenshot="); ok {
			if err := os.WriteFile(out, []byte("image"), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 9
			}
		}
	}
	return 0
}

// snapFixture is an empty working directory, a stub browser and a page server
// that answers 404 for /missing.
type snapFixture struct {
	dir, url, record string
	find             func() (browser.Browser, error)
}

func newSnapFixture(t *testing.T) snapFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), exeName("snap-browser"))
	installBinary(t, path)
	f := snapFixture{
		dir:    realTempDir(t),
		record: filepath.Join(t.TempDir(), "args"),
		find:   func() (browser.Browser, error) { return browser.Browser{Name: "Stub", Path: path}, nil },
	}
	t.Setenv(snapRecordEnv, f.record)
	t.Setenv(snapFailEnv, "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	f.url = server.URL
	return f
}

func (f snapFixture) snap(args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = Run(context.Background(), append([]string{"snap"}, args...),
		Env{Cwd: f.dir, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, FindBrowser: f.find})
	return out.String(), errOut.String(), code
}

// wantShot checks a successful snap that printed out, and that the browser
// got args. It returns all the browser's arguments.
func (f snapFixture) wantShot(t *testing.T, out string, args, want []string) []string {
	t.Helper()
	stdout, stderr, code := f.snap(args...)
	if stdout != "wrote "+out+"\n" || stderr != "" || code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	path := resolveIn(f.dir, out)
	if got := readFile(t, path); got != "image" {
		t.Errorf("%s holds %q", path, got)
	}
	got := strings.Split(readFile(t, f.record), "\n")
	for _, arg := range append(want, "--screenshot="+path) {
		if !slices.Contains(got, arg) {
			t.Errorf("the browser got %q, without %q", got, arg)
		}
	}
	return got
}

func TestSnapDefaults(t *testing.T) {
	f := newSnapFixture(t)
	args := f.wantShot(t, ".kalfa-shots/review.png", []string{f.url + "/review"},
		[]string{"--window-size=1280,800", f.url + "/review"})
	for _, arg := range args {
		if strings.HasPrefix(arg, "--virtual-time-budget") {
			t.Errorf("the browser got %q without --wait-ms", arg)
		}
	}
	f.wantShot(t, ".kalfa-shots/index.png", []string{f.url + "/"}, nil)
}

func TestSnapOptions(t *testing.T) {
	f := newSnapFixture(t)
	f.wantShot(t, "shots/phone.png",
		[]string{f.url + "/review", "--out", "shots/phone.png", "--size", "390x10000", "--wait-ms", "250"},
		[]string{"--window-size=390,10000", "--virtual-time-budget=250"})
	absolute := filepath.Join(realTempDir(t), "a.png")
	f.wantShot(t, absolute, []string{f.url, "--out", absolute, "--size", "1x1", "--wait-ms", "600000"},
		[]string{"--window-size=1,1", "--virtual-time-budget=600000"})
}

func TestSnapDefaultName(t *testing.T) {
	for page, want := range map[string]string{
		"http://127.0.0.1":                    "index",
		"http://127.0.0.1/?tab=a#b":           "index",
		"http://127.0.0.1/../":                "index",
		"http://127.0.0.1/a/b//c/":            "a-b-c",
		"http://127.0.0.1/a%20b/%C3%A9t_1-x":  "a-b-t_1-x",
		"http://127.0.0.1/.hidden/page.html.": "hidden-page.html",
	} {
		u, err := url.Parse(page)
		if err != nil {
			t.Fatal(err)
		}
		if got := defaultSnapOut(u); got != ".kalfa-shots/"+want+".png" {
			t.Errorf("%s: %q, want the name %q", page, got, want)
		}
	}
}

func TestSnapRefuses(t *testing.T) {
	f := newSnapFixture(t)
	find := f.find
	refused := func(name, reason string, args ...string) {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := f.snap(args...)
			if code != 1 || stdout != "" || !strings.Contains(stderr, reason) {
				t.Errorf("code %d, stdout %q, stderr %q, want 1 and %q", code, stdout, stderr, reason)
			}
			if exists(f.record) {
				t.Error("the browser was started")
			}
			if exists(filepath.Join(f.dir, ".kalfa-shots")) {
				t.Error(".kalfa-shots was created")
			}
		})
	}
	page := f.url + "/review"
	for _, size := range []string{"", "1280", "1280x", "x800", "0x800", "1280x0", "-1x800", "10001x800", "1280x10001",
		"1280X800", "1280x800x2", "12.5x800", " 1280x800", "99999999999999999999x800"} {
		refused("--size "+size, "error: option '--size <WxH>' argument '"+size+"' is invalid.", page, "--size", size)
	}
	for _, wait := range []string{"", "-1", "+1", "1.5", "1e3", "soon", "600001", "99999999999999999999"} {
		refused("--wait-ms "+wait, "error: option '--wait-ms <n>' argument '"+wait+"' is invalid.", page, "--wait-ms", wait)
	}
	for _, out := range []string{"", "a", "a.jpg", "a.png.txt", "shots/"} {
		refused("--out "+out, "error: option '--out <file>' argument '"+out+"' is invalid.", page, "--out", out)
	}
	refused("no url", "missing required argument 'url'")
	refused("not a url", "not a URL", "http://127.0.0.1/%zz")
	refused("another scheme", "only http, https and file URLs", "127.0.0.1/review")
	refused("a page that does not load", "answered 404", f.url+"/missing")

	f.find = func() (browser.Browser, error) { return browser.Browser{}, browser.ErrNotFound }
	refused("no browser", browser.ErrNotFound.Error(), page)
	f.find = find

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	refused("no server", "the page did not load", closed.URL)
}

func TestSnapBrowserFails(t *testing.T) {
	f := newSnapFixture(t)
	t.Setenv(snapFailEnv, "GPU process crashed")
	stdout, stderr, code := f.snap(f.url + "/review")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "Stub failed") || !strings.Contains(stderr, "GPU process crashed") {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if exists(filepath.Join(f.dir, ".kalfa-shots", "review.png")) {
		t.Error("a failed snap left an image")
	}
}
