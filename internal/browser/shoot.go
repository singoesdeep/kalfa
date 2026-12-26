package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/process"
)

// Options say what to photograph.
type Options struct {
	// URL is an http, https or file URL.
	URL string
	// Out is the image file to write. Its directory is created, and a file
	// already there is removed, whether or not the shot then succeeds.
	Out string
	// Width and Height are the window's size in pixels. Both must be above
	// 0; there is no default.
	Width, Height int
	// Wait is how much virtual time the page gets before the shot; 0 takes
	// it once the page has loaded.
	Wait time.Duration
}

// The limits of the page check and of the browser, to which Wait is added.
// Variables only so tests can shorten them; nothing else assigns them.
var (
	pageTimeout    = 30 * time.Second
	browserTimeout = 60 * time.Second
)

// stderrLimit is how many of the browser's last stderr bytes an error holds.
const stderrLimit = 4000

// Shoot writes a screenshot of opts.URL to opts.Out with a headless b.
//
// The page is requested first, because a headless browser photographs its own
// error page and exits 0 when a server is down: a page that cannot be had, or
// answers 400 or above, is an error and starts no browser. After an error
// there is no file at opts.Out.
func Shoot(ctx context.Context, b Browser, opts Options) (err error) {
	if opts.Out == "" {
		return errors.New("no output file given")
	}
	out, err := filepath.Abs(opts.Out)
	if err != nil {
		return err
	}
	// Checked because os.Remove would delete an empty directory.
	if info, err := os.Lstat(out); err == nil && info.IsDir() {
		return fmt.Errorf("the output %s is a directory", out)
	}
	// First of all, so that no failure leaves an image that looks new.
	if err := os.Remove(out); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot remove the old screenshot: %w", err)
	}
	defer func() {
		if err != nil {
			removeRetrying(func() error {
				if err := os.Remove(out); !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				return nil
			})
		}
	}()

	if opts.Width <= 0 || opts.Height <= 0 {
		return fmt.Errorf("the window size %dx%d is not positive", opts.Width, opts.Height)
	}
	if err := checkPage(ctx, opts.URL); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
		return err
	}
	return run(ctx, b, out, opts)
}

// checkPage is an error unless the page at raw can be loaded.
func checkPage(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("not a URL: %w", err)
	}
	switch u.Scheme {
	case "http", "https":
		return checkServer(ctx, raw)
	case "file":
		path := filePath(u)
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("the page did not load: %w", err)
		}
		if info.IsDir() {
			return fmt.Errorf("the page did not load: %s is a directory", path)
		}
		return nil
	}
	return fmt.Errorf("cannot take a screenshot of %q: only http, https and file URLs are supported", raw)
}

func checkServer(ctx context.Context, raw string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return fmt.Errorf("the page did not load: %w", err)
	}
	// Asked for as a browser does (ADR 0367): dev servers answer a
	// single-page app's routes with 404 unless HTML is accepted, and a page
	// may set a cookie and redirect to itself.
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		// A Transport without Proxy uses none.
		Transport: &http.Transport{DisableKeepAlives: true},
		Jar:       jar,
		Timeout:   pageTimeout,
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("the page did not load: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("the page did not load: %s answered %s", raw, resp.Status)
	}
	return nil
}

// filePath is the local path of a file URL.
func filePath(u *url.URL) string {
	path := u.Path
	if runtime.GOOS == "windows" {
		if len(path) > 2 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		path = "//" + u.Host + path
	}
	return filepath.FromSlash(path)
}

// run starts the browser and waits for its image at out.
func run(ctx context.Context, b Browser, out string, opts Options) error {
	// An already-cancelled context starts nothing (ADR 0306).
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("the screenshot was cancelled: %w", err)
	}
	profile, err := os.MkdirTemp("", "kalfa-browser-")
	if err != nil {
		return err
	}
	// Windows may hold the profile's files for a moment after the browser is
	// gone. One that cannot be removed does not spoil the shot.
	defer removeRetrying(func() error { return os.RemoveAll(profile) })

	args := []string{
		"--headless=new",
		"--screenshot=" + out,
		"--window-size=" + strconv.Itoa(opts.Width) + "," + strconv.Itoa(opts.Height),
		"--hide-scrollbars",
		"--no-first-run",
		"--no-default-browser-check",
		// Its own profile, so that it never hands the URL over to the
		// user's running browser.
		"--user-data-dir=" + profile,
	}
	limit := browserTimeout
	if opts.Wait > 0 {
		limit += opts.Wait
		// Rounded up: a budget of 0 would be no wait.
		ms := (opts.Wait + time.Millisecond - 1) / time.Millisecond
		args = append(args, "--virtual-time-budget="+strconv.FormatInt(int64(ms), 10))
	}
	args = append(args, opts.URL)

	// Absolute, so that a wrapper in the working directory is not looked up
	// on PATH.
	path, err := filepath.Abs(b.Path)
	if err != nil {
		return err
	}
	if err := checkBatchArgs(path, args); err != nil {
		return err
	}
	cmd := exec.Command(path, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = process.StdioDrain
	group, err := process.Start(cmd)
	if err != nil {
		return fmt.Errorf("%s did not start: %w", b.Name, err)
	}

	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	stop := context.AfterFunc(limited, func() {
		process.KillTree(cmd.Process, process.KillTreeOptions{Fallback: true})
	})
	waitErr := cmd.Wait()
	finished := stop()
	group.Kill()

	if !finished {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("the screenshot was cancelled: %w%s", err, stderrTail(stderr.String()))
		}
		return fmt.Errorf("%s timed out after %s%s", b.Name, limit, stderrTail(stderr.String()))
	}
	// A helper process that kept stderr open does not spoil an exit 0.
	if waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return fmt.Errorf("%s failed: %w%s", b.Name, waitErr, stderrTail(stderr.String()))
	}
	if info, err := os.Stat(out); err != nil {
		return fmt.Errorf("%s exited 0 but wrote no screenshot%s", b.Name, stderrTail(stderr.String()))
	} else if info.Size() == 0 {
		return fmt.Errorf("%s exited 0 but the screenshot is empty%s", b.Name, stderrTail(stderr.String()))
	}
	return nil
}

// checkBatchArgs refuses arguments that cmd.exe would interpret when the
// browser is a batch file, which Windows runs through cmd.exe: the & of a
// query string would start a second command (ADR 0366).
func checkBatchArgs(path string, args []string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".cmd" && ext != ".bat" {
		return nil
	}
	for _, arg := range args {
		if strings.ContainsAny(arg, `"%^&|<>`) {
			return fmt.Errorf("cannot pass %q to the batch file %s: point %s at an .exe instead", arg, path, EnvVar)
		}
	}
	return nil
}

// removeRetrying calls remove until it succeeds, for at most 2 seconds.
func removeRetrying(remove func() error) {
	for try := 0; try < 20; try++ {
		if remove() == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// stderrTail is ":\n" and the end of text, or "" when there is none.
func stderrTail(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if len(text) > stderrLimit {
		// The cut may split a character.
		text = strings.ToValidUTF8(text[len(text)-stderrLimit:], "")
	}
	return ":\n" + text
}
