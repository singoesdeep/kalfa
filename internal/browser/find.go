// Package browser finds a Chromium-family browser on the machine and takes
// headless screenshots with it (docs/VISUAL.md V3).
//
// The browser is started without --no-sandbox. Where its sandbox cannot
// work, for example as root in a container, point KALFA_BROWSER at a wrapper
// script that adds the flag:
//
//	#!/bin/sh
//	exec chromium --no-sandbox "$@"
package browser

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// EnvVar names the environment variable that overrides the search.
const EnvVar = "KALFA_BROWSER"

// ErrNotFound is returned by Find when the machine has no browser it knows.
var ErrNotFound = errors.New("no browser found: install Chrome, Edge, Chromium or Brave, or set " + EnvVar + " to the path of one")

// Browser is a browser that was found.
type Browser struct {
	// Name is "Chrome", "Edge", "Chromium" or "Brave", or, for one named by
	// KALFA_BROWSER, the base name of its file.
	Name string
	Path string
}

// Finder looks for a browser. A nil or empty field uses the real machine, so
// the zero value is the one to use outside tests.
type Finder struct {
	GOOS     string
	Getenv   func(string) string
	LookPath func(string) (string, error)
	IsFile   func(string) bool
}

// candidates are the browsers in order of preference.
var candidates = []struct {
	name string
	// commands are its names on PATH.
	commands []string
	// windows is its path below a program directory, darwin its full path.
	windows, darwin string
}{
	{"Chrome", []string{"google-chrome", "google-chrome-stable", "chrome"},
		`Google\Chrome\Application\chrome.exe`,
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
	{"Edge", []string{"microsoft-edge", "microsoft-edge-stable", "msedge"},
		`Microsoft\Edge\Application\msedge.exe`,
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
	{"Chromium", []string{"chromium", "chromium-browser"},
		`Chromium\Application\chrome.exe`,
		"/Applications/Chromium.app/Contents/MacOS/Chromium"},
	{"Brave", []string{"brave-browser", "brave"},
		`BraveSoftware\Brave-Browser\Application\brave.exe`,
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
}

// Find returns the browser KALFA_BROWSER names, or else the first of Chrome,
// Edge, Chromium and Brave that is on PATH or in its usual install place. A
// KALFA_BROWSER that does not resolve is an error, never a fallback to
// another browser. With none found the error is ErrNotFound.
func (f Finder) Find() (Browser, error) {
	f = f.withDefaults()
	if value := strings.TrimSpace(f.Getenv(EnvVar)); value != "" {
		if path, err := f.LookPath(value); err == nil {
			return Browser{Name: baseName(path), Path: path}, nil
		}
		if f.IsFile(value) {
			return Browser{Name: baseName(value), Path: value}, nil
		}
		return Browser{}, fmt.Errorf("%s is %q, which is neither a file nor a command on PATH", EnvVar, value)
	}

	// Paths are joined by hand: GOOS need not be the system this runs on.
	var programDirs []string
	if f.GOOS == "windows" {
		for _, name := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if dir := f.Getenv(name); dir != "" {
				programDirs = append(programDirs, strings.TrimRight(dir, `\`))
			}
		}
	}
	for _, c := range candidates {
		for _, command := range c.commands {
			if path, err := f.LookPath(command); err == nil {
				return Browser{Name: c.name, Path: path}, nil
			}
		}
		var places []string
		for _, dir := range programDirs {
			places = append(places, dir+`\`+c.windows)
		}
		if f.GOOS == "darwin" {
			places = append(places, c.darwin)
		}
		for _, path := range places {
			if f.IsFile(path) {
				return Browser{Name: c.name, Path: path}, nil
			}
		}
	}
	return Browser{}, ErrNotFound
}

func (f Finder) withDefaults() Finder {
	if f.GOOS == "" {
		f.GOOS = runtime.GOOS
	}
	if f.Getenv == nil {
		f.Getenv = os.Getenv
	}
	if f.LookPath == nil {
		f.LookPath = exec.LookPath
	}
	if f.IsFile == nil {
		f.IsFile = func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && !info.IsDir()
		}
	}
	return f
}

// baseName is the last element of path, with either separator, without .exe.
func baseName(path string) string {
	name := path[strings.LastIndexAny(path, `/\`)+1:]
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".exe") {
		name = name[:len(name)-4]
	}
	return name
}
