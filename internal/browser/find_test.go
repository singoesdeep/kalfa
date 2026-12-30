package browser

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// fakeFinder is a Finder for a machine with the given environment, commands
// on PATH (name to path) and files. No test uses the zero Finder.
func fakeFinder(goos string, env, onPath map[string]string, files ...string) Finder {
	return Finder{
		GOOS:   goos,
		Getenv: func(name string) string { return env[name] },
		LookPath: func(name string) (string, error) {
			if path, ok := onPath[name]; ok {
				return path, nil
			}
			return "", exec.ErrNotFound
		},
		IsFile: func(path string) bool {
			for _, f := range files {
				if f == path {
					return true
				}
			}
			return false
		},
	}
}

var windowsEnv = map[string]string{
	"ProgramFiles":      `C:\Program Files`,
	"ProgramFiles(x86)": `C:\Program Files (x86)`,
	"LocalAppData":      `C:\Users\u\AppData\Local`,
}

// Every browser is installed; each is then taken away in turn.
func TestFindOrder(t *testing.T) {
	t.Parallel()
	linux := [][2]string{
		{"Chrome", "google-chrome"}, {"Chrome", "google-chrome-stable"}, {"Chrome", "chrome"},
		{"Edge", "microsoft-edge"}, {"Edge", "microsoft-edge-stable"}, {"Edge", "msedge"},
		{"Chromium", "chromium"}, {"Chromium", "chromium-browser"},
		{"Brave", "brave-browser"}, {"Brave", "brave"},
	}
	for i := range linux {
		onPath := map[string]string{}
		for _, c := range linux[i:] {
			onPath[c[1]] = "/usr/bin/" + c[1]
		}
		want := Browser{Name: linux[i][0], Path: "/usr/bin/" + linux[i][1]}
		if got, err := fakeFinder("linux", nil, onPath).Find(); err != nil || got != want {
			t.Errorf("linux from %s: %+v, %v; want %+v", linux[i][1], got, err, want)
		}
	}

	darwin := []Browser{
		{"Chrome", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		{"Edge", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
		{"Chromium", "/Applications/Chromium.app/Contents/MacOS/Chromium"},
		{"Brave", "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
	}
	var windows []Browser
	for _, c := range [][2]string{
		{"Chrome", `Google\Chrome\Application\chrome.exe`},
		{"Edge", `Microsoft\Edge\Application\msedge.exe`},
		{"Chromium", `Chromium\Application\chrome.exe`},
		{"Brave", `BraveSoftware\Brave-Browser\Application\brave.exe`},
	} {
		for _, dir := range []string{`C:\Program Files`, `C:\Program Files (x86)`, `C:\Users\u\AppData\Local`} {
			windows = append(windows, Browser{c[0], dir + `\` + c[1]})
		}
	}
	for goos, installed := range map[string][]Browser{"darwin": darwin, "windows": windows} {
		for i, want := range installed {
			var files []string
			for _, b := range installed[i:] {
				files = append(files, b.Path)
			}
			if got, err := fakeFinder(goos, windowsEnv, nil, files...).Find(); err != nil || got != want {
				t.Errorf("%s: %+v, %v; want %+v", goos, got, err, want)
			}
		}
	}
}

// PATH comes before the install places of the same browser, but a preferred
// browser in its install place comes before another one on PATH.
func TestFindPathAndInstallPlaces(t *testing.T) {
	t.Parallel()
	chrome := `C:\Program Files\Google\Chrome\Application\chrome.exe`
	got, err := fakeFinder("windows", windowsEnv, map[string]string{"msedge": `D:\msedge.exe`}, chrome).Find()
	if want := (Browser{"Chrome", chrome}); err != nil || got != want {
		t.Errorf("Edge on PATH: %+v, %v; want %+v", got, err, want)
	}
	got, err = fakeFinder("windows", windowsEnv, map[string]string{"chrome": `D:\chrome.exe`}, chrome).Find()
	if want := (Browser{"Chrome", `D:\chrome.exe`}); err != nil || got != want {
		t.Errorf("Chrome on PATH: %+v, %v; want %+v", got, err, want)
	}
}

func TestFindOverride(t *testing.T) {
	t.Parallel()
	all := map[string]string{
		"google-chrome": "/usr/bin/google-chrome", "microsoft-edge": "/usr/bin/microsoft-edge",
		"chromium": "/usr/bin/chromium", "brave": "/usr/bin/brave",
	}
	cases := []struct {
		value string
		want  Browser
	}{
		{"brave", Browser{"brave", "/usr/bin/brave"}},
		{" /opt/my browser/wrap.sh ", Browser{"wrap.sh", "/opt/my browser/wrap.sh"}},
		{`D:\b\Vivaldi.EXE`, Browser{"Vivaldi", `D:\b\Vivaldi.EXE`}},
		{"  ", Browser{"Chrome", "/usr/bin/google-chrome"}},
	}
	for _, goos := range []string{"windows", "darwin", "linux"} {
		for _, tc := range cases {
			f := fakeFinder(goos, map[string]string{EnvVar: tc.value}, all, "/opt/my browser/wrap.sh", `D:\b\Vivaldi.EXE`)
			if got, err := f.Find(); err != nil || got != tc.want {
				t.Errorf("%s %q: %+v, %v; want %+v", goos, tc.value, got, err, tc.want)
			}
		}
		got, err := fakeFinder(goos, map[string]string{EnvVar: "no-such-browser"}, all).Find()
		if err == nil || got != (Browser{}) || !strings.Contains(err.Error(), "no-such-browser") {
			t.Errorf("%s unresolved: %+v, %v", goos, got, err)
		}
		if errors.Is(err, ErrNotFound) {
			t.Errorf("%s unresolved: %v is ErrNotFound", goos, err)
		}
	}
}

func TestFindNothing(t *testing.T) {
	t.Parallel()
	for _, goos := range []string{"windows", "darwin", "linux"} {
		// Without the program directories, no path may be tried below "".
		f := fakeFinder(goos, nil, nil, `\Google\Chrome\Application\chrome.exe`, `Google\Chrome\Application\chrome.exe`)
		if got, err := f.Find(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %+v, %v", goos, got, err)
		}
	}
	for _, word := range []string{"Chrome", "Edge", "Chromium", "Brave", "KALFA_BROWSER"} {
		if !strings.Contains(ErrNotFound.Error(), word) {
			t.Errorf("ErrNotFound does not name %s: %v", word, ErrNotFound)
		}
	}
}
