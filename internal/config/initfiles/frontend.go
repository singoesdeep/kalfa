package initfiles

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/runner"
)

// screensMarker is the last line of the starter's commented lint gate, which
// ends its gate list. The commented screenshot gate goes right after it. A
// test fails when the starter no longer has this line (ADR 0370).
const screensMarker = "  #   heavy: false            # a light check: takes no gate slot (policy.gate_slots)\n"

const (
	toolNext         = "next"
	toolReactScripts = "react-scripts"
	toolVite         = "vite"

	defaultScript   = "dev"
	defaultWailsDir = "frontend"
)

var (
	// frontendTools are the packages that make a project a frontend, in the
	// order they are looked for.
	frontendTools = []string{toolNext, toolReactScripts, toolVite}
	// devScripts are the script names that may start a dev server, in order.
	devScripts = []string{defaultScript, "start", "serve"}

	// What a name must look like to be written into kalfa.yaml. Neither
	// allows a line break, a space or a shell metacharacter.
	safeScript = regexp.MustCompile(`^[A-Za-z0-9:._-]+$`)
	safeDir    = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

// frontend is what init found out about a project's web frontend.
type frontend struct {
	tool string
	// dir is the frontend's directory, relative to the repository and with
	// forward slashes; "." is the repository's root.
	dir string
	// pm is the package manager's command.
	pm     string
	script string
	// scriptFound is whether package.json has script, which is otherwise a
	// guess.
	scriptFound bool
}

// detectFrontend looks for a frontend in cwd: a package.json with one of
// frontendTools, or a Wails project. A file that is missing or malformed
// counts as absent, so detection never fails.
func detectFrontend(cwd string) (frontend, bool) {
	dir := "."
	pkg := readObject(filepath.Join(cwd, "package.json"))
	tool := toolOf(pkg)
	if tool == "" {
		wails := readObject(filepath.Join(cwd, "wails.json"))
		if wails == nil {
			return frontend{}, false
		}
		dir = wailsDir(wails)
		pkg = readObject(filepath.Join(cwd, filepath.FromSlash(dir), "package.json"))
		if tool = toolOf(pkg); tool == "" {
			tool = toolVite
		}
	}
	script, found := devScript(pkg, tool)
	return frontend{
		tool:        tool,
		dir:         dir,
		pm:          packageManager(cwd, dir),
		script:      script,
		scriptFound: found,
	}, true
}

// readObject is the JSON object in the file at path, or nil when there is
// none to read. npm accepts a byte order mark, so it is skipped here too.
func readObject(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var object map[string]any
	if json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &object) != nil {
		return nil
	}
	return object
}

// toolOf is the first of frontendTools that pkg depends on, or "".
func toolOf(pkg map[string]any) string {
	for _, tool := range frontendTools {
		for _, key := range []string{"dependencies", "devDependencies"} {
			deps, _ := pkg[key].(map[string]any)
			if _, ok := deps[tool]; ok {
				return tool
			}
		}
	}
	return ""
}

// wailsDir is the frontend's directory in a Wails project. One that is
// outside the repository, or not safe to write into a command, is replaced
// by Wails' default.
func wailsDir(wails map[string]any) string {
	dir, _ := wails["frontend:dir"].(string)
	if !safeDir.MatchString(dir) || !filepath.IsLocal(dir) {
		return defaultWailsDir
	}
	return path.Clean(dir)
}

// devScript is the script that starts tool's dev server: the first of
// devScripts that runs tool, else the first that exists, else a guess, for
// which it returns false.
func devScript(pkg map[string]any, tool string) (string, bool) {
	scripts, _ := pkg["scripts"].(map[string]any)
	// \b would also find vite in vite-node.
	runsTool := regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(tool) + `($|[^A-Za-z0-9_-])`)
	first := ""
	for _, name := range devScripts {
		command, ok := scripts[name].(string)
		if !ok {
			continue
		}
		if runsTool.MatchString(command) {
			return name, true
		}
		if first == "" {
			first = name
		}
	}
	if first != "" {
		return first, true
	}
	return defaultScript, false
}

// packageManager is the command of the package manager whose lockfile is in
// the frontend's directory, else in cwd, else npm. It is the first word of
// the install command, so it agrees with isolation.setup.
func packageManager(cwd, dir string) string {
	for _, d := range []string{filepath.Join(cwd, filepath.FromSlash(dir)), cwd} {
		if setup := runner.DetectSetup(d); len(setup) > 0 {
			pm, _, _ := strings.Cut(setup[0], " ")
			return pm
		}
	}
	return "npm"
}

// serveCommand is the command that starts the dev server on 127.0.0.1 and
// the port Kalfa picks. The names in it are checked again here, where they
// become part of the file.
func (f frontend) serveCommand() string {
	script, dir := f.script, f.dir
	if !safeScript.MatchString(script) {
		script = defaultScript
	}
	if !safeDir.MatchString(dir) {
		dir = defaultWailsDir
	}
	command := f.pm + " run " + script
	args := ""
	switch f.tool {
	case toolVite:
		args = "--host 127.0.0.1 --port {port} --strictPort"
	case toolNext:
		args = "-H 127.0.0.1 -p {port}"
	}
	if args != "" {
		if f.pm == "npm" {
			command += " --" // npm keeps the options for itself without it
		}
		command += " " + args
	}
	if dir != "." {
		command = "cd " + dir + " && " + command
	}
	return command
}

// screensGate is the commented screenshot gate for f. Removing the first
// "# " of every line makes it a gate; the prose is commented twice, so it
// stays a comment.
func (f frontend) screensGate() string {
	prose := []string{
		"Screenshots of the app, for the reviewer to look at. To turn this on,",
		"remove the first \"# \" from each line of this gate. For more pages, join",
		"one `kalfa snap` per page with &&. It needs a Chromium-family browser;",
		"`kalfa doctor` says which one it would use. Keep the dev server bound to",
		"127.0.0.1, so the unfinished app is not open to your network.",
	}
	if f.tool == toolReactScripts {
		prose = append(prose,
			"react-scripts takes its port from PORT, which Kalfa sets. Put",
			"BROWSER=none and HOST=127.0.0.1 in .env next to its package.json.")
	}
	if !f.scriptFound {
		prose = append(prose,
			"No dev script was found in package.json: correct the serve.run line.")
	}
	const url = "http://127.0.0.1:{port}/"
	var b strings.Builder
	for _, line := range prose {
		b.WriteString("  # # " + line + "\n")
	}
	for _, line := range []string{
		"- name: screens",
		"  serve:",
		"    run: " + config.YAMLString(f.serveCommand()),
		"    ready_url: " + config.YAMLString(url),
		"  run: " + config.YAMLString("kalfa snap "+url+" --out .kalfa-shots/index.png"),
		"  outputs: [" + config.YAMLString(".kalfa-shots/*.png") + "]",
	} {
		b.WriteString("  # " + line + "\n")
	}
	return b.String()
}
