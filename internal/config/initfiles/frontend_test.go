package initfiles

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
)

const viteArgs = "--host 127.0.0.1 --port {port} --strictPort"

func TestStarterHasScreensMarker(t *testing.T) {
	for _, codex := range []bool{true, false} {
		base := config.ExampleConfigFor(codex)
		if n := strings.Count(base, screensMarker); n != 1 {
			t.Fatalf("codex %v: the starter has the marker %d times, want 1", codex, n)
		}
		// It must end the gate list, or the gate lands in the middle of it.
		_, after, _ := strings.Cut(base, screensMarker)
		if !strings.HasPrefix(after, "\npolicy:\n") {
			t.Errorf("codex %v: the marker is not the end of the gate list", codex)
		}
	}
}

// screensBlock runs init on files and returns the lines it added to the gate
// list, having checked that they are all comments and that nothing else but
// isolation.setup differs from the starter.
func screensBlock(t *testing.T, files map[string]string) (cwd, text, block string) {
	t.Helper()
	cwd = t.TempDir()
	for name, content := range files {
		write(t, filepath.Join(cwd, filepath.FromSlash(name)), content)
	}
	mustWrite(t, cwd, false, true)
	text = read(t, filepath.Join(cwd, "kalfa.yaml"))

	head, tail, _ := strings.Cut(config.ExampleConfig, screensMarker)
	head += screensMarker
	rest, ok := strings.CutPrefix(text, head)
	if !ok {
		t.Fatal("the text before the gate changed")
	}
	end := strings.Index(rest, "\npolicy:\n")
	if end < 0 {
		t.Fatal("no policy after the gates")
	}
	block, after := rest[:end], rest[end:]
	setupAt := strings.Index(tail, config.SetupPlaceholder)
	if !strings.HasPrefix(after, tail[:setupAt]) ||
		!strings.HasSuffix(after, tail[setupAt+len(config.SetupPlaceholder):]) {
		t.Error("the text after the gate changed")
	}
	for _, line := range strings.Split(strings.TrimSuffix(block, "\n"), "\n") {
		if !strings.HasPrefix(line, "  # ") || strings.ContainsAny(line, "\r\u0085\u2028\u2029") {
			t.Errorf("not a comment line: %q", line)
		}
	}
	return cwd, text, block
}

// checkScreens checks the config init writes for files, as written and with
// the gate uncommented, and returns the gate's lines.
func checkScreens(t *testing.T, files map[string]string, serveRun string) string {
	t.Helper()
	cwd, text, block := screensBlock(t, files)

	starter := t.TempDir()
	write(t, filepath.Join(starter, "kalfa.yaml"), config.ExampleConfig)
	want := loadConfig(t, starter).Gates
	if got := loadConfig(t, cwd).Gates; !reflect.DeepEqual(got, want) {
		t.Errorf("gates as written = %+v, want the starter's", got)
	}

	var on strings.Builder
	for _, line := range strings.SplitAfter(block, "\n") {
		on.WriteString(strings.Replace(line, "# ", "", 1))
	}
	write(t, filepath.Join(cwd, "kalfa.yaml"), strings.Replace(text, block, on.String(), 1))
	got := loadConfig(t, cwd).Gates
	if len(got) != len(want)+1 || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("gates uncommented = %+v, want the starter's and one more", got)
	}
	gate := got[len(want)]
	if gate.Name != "screens" || gate.Serve == nil {
		t.Fatalf("gate = %+v", gate)
	}
	if gate.Serve.Run != serveRun {
		t.Errorf("serve.run = %q, want %q", gate.Serve.Run, serveRun)
	}
	if gate.Serve.ReadyURL != "http://127.0.0.1:{port}/" {
		t.Errorf("serve.ready_url = %q", gate.Serve.ReadyURL)
	}
	if gate.Run != "kalfa snap http://127.0.0.1:{port}/ --out .kalfa-shots/index.png" {
		t.Errorf("run = %q", gate.Run)
	}
	if !reflect.DeepEqual(gate.Outputs, []string{".kalfa-shots/*.png"}) {
		t.Errorf("outputs = %q", gate.Outputs)
	}
	return block
}

func TestInitWritesScreensGate(t *testing.T) {
	const (
		vitePkg  = `{"devDependencies":{"vite":"^6"},"scripts":{"dev":"vite"}}`
		nextPkg  = `{"dependencies":{"next":"15"},"scripts":{"dev":"next dev"}}`
		reactPkg = `{"dependencies":{"react-scripts":"5"},"scripts":{"start":"react-scripts start"}}`
		npmVite  = "npm run dev -- " + viteArgs
		wailsRun = "cd frontend && " + npmVite
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		run   string
	}{
		{"vite", map[string]string{"package.json": vitePkg}, npmVite},
		{"next", map[string]string{"package.json": nextPkg}, "npm run dev -- -H 127.0.0.1 -p {port}"},
		{"react-scripts", map[string]string{"package.json": reactPkg}, "npm run start"},
		{"next before vite, whichever section", map[string]string{
			"package.json": `{"dependencies":{"vite":"6"},"devDependencies":{"next":"15"},"scripts":{"dev":"next"}}`,
		}, "npm run dev -- -H 127.0.0.1 -p {port}"},
		{"byte order mark", map[string]string{"package.json": "\ufeff" + vitePkg}, npmVite},

		{"npm lockfile", map[string]string{"package.json": vitePkg, "package-lock.json": ""}, npmVite},
		{"pnpm", map[string]string{"package.json": vitePkg, "pnpm-lock.yaml": ""}, "pnpm run dev " + viteArgs},
		{"yarn", map[string]string{"package.json": vitePkg, "yarn.lock": ""}, "yarn run dev " + viteArgs},
		{"bun.lockb", map[string]string{"package.json": vitePkg, "bun.lockb": ""}, "bun run dev " + viteArgs},
		{"bun.lock", map[string]string{"package.json": vitePkg, "bun.lock": ""}, "bun run dev " + viteArgs},

		{"the script that runs the tool", map[string]string{
			"package.json": `{"devDependencies":{"vite":"6"},"scripts":{"dev":"vite-node api.ts","start":"node .","serve":"FOO=1 vite"}}`,
		}, "npm run serve -- " + viteArgs},
		{"the first script when none runs the tool", map[string]string{
			"package.json": `{"devDependencies":{"vite":"6"},"scripts":{"serve":"node b.js","start":"node a.js"}}`,
		}, "npm run start -- " + viteArgs},

		{"wails, default directory", map[string]string{
			"wails.json": `{"name":"app"}`, "frontend/package.json": vitePkg,
		}, wailsRun},
		{"wails, custom directory", map[string]string{
			"wails.json": `{"frontend:dir":"./web/ui/"}`, "web/ui/package.json": nextPkg,
		}, "cd web/ui && npm run dev -- -H 127.0.0.1 -p {port}"},
		{"wails, frontend in the root", map[string]string{
			"wails.json": `{"frontend:dir":"."}`, "package.json": `{"scripts":{"start":"x"}}`,
		}, "npm run start -- " + viteArgs},
		{"wails, lockfile beside the frontend wins", map[string]string{
			"wails.json": `{}`, "frontend/package.json": vitePkg, "frontend/pnpm-lock.yaml": "", "yarn.lock": "",
		}, "cd frontend && pnpm run dev " + viteArgs},
		{"wails, lockfile in the root", map[string]string{
			"wails.json": `{}`, "frontend/package.json": vitePkg, "yarn.lock": "",
		}, "cd frontend && yarn run dev " + viteArgs},
		{"wails beside a package.json without a tool", map[string]string{
			"wails.json": `{}`, "package.json": `{"devDependencies":{"prettier":"3"}}`, "frontend/package.json": vitePkg,
		}, wailsRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := checkScreens(t, tc.files, tc.run)
			if strings.Contains(block, "No dev script") {
				t.Error("says that no dev script was found")
			}
			if got, want := strings.Contains(block, "BROWSER=none"), tc.name == "react-scripts"; got != want {
				t.Errorf("the react-scripts note is there: %v, want %v", got, want)
			}
			for _, s := range []string{"&&", "`kalfa doctor`", "Chromium", "127.0.0.1"} {
				if !strings.Contains(block, s) {
					t.Errorf("the comment lacks %q", s)
				}
			}
		})
	}
}

func TestInitWithoutADevScriptSaysSo(t *testing.T) {
	const run = "npm run dev -- " + viteArgs
	for name, tc := range map[string]struct {
		files map[string]string
		run   string
	}{
		"no scripts": {map[string]string{"package.json": `{"dependencies":{"vite":"6"}}`}, run},
		"other scripts": {map[string]string{
			"package.json": `{"dependencies":{"vite":"6"},"scripts":{"build":"vite build"}}`,
		}, run},
		"malformed scripts": {map[string]string{
			"package.json": `{"dependencies":{"vite":"6"},"scripts":["vite"]}`,
		}, run},
		"wails without a package.json": {map[string]string{"wails.json": `{}`}, "cd frontend && " + run},
		"wails with an invalid package.json": {map[string]string{
			"wails.json": `{}`, "frontend/package.json": `{`,
		}, "cd frontend && " + run},
	} {
		t.Run(name, func(t *testing.T) {
			if block := checkScreens(t, tc.files, tc.run); !strings.Contains(block, "No dev script was found") {
				t.Errorf("does not say that no dev script was found:\n%s", block)
			}
		})
	}
}

func TestInitIgnoresHostileNames(t *testing.T) {
	const run = "npm run dev -- " + viteArgs
	for _, dir := range []string{
		`"web\npolicy: {}"`, `"web\r\nx: 1"`, `"web\n"`, `"web\u2028x: 1"`, `"web\u0085x: 1"`,
		`"web && calc"`, `"web\" # "`, `"$(calc)"`, `"/etc"`, `"C:/web"`, `"C:\\web"`, `"\\\\host\\web"`,
		`".."`, `"../web"`, `"web/../../x"`, `""`, `5`, `null`, `["web"]`,
	} {
		t.Run("directory "+dir, func(t *testing.T) {
			checkScreens(t, map[string]string{"wails.json": `{"frontend:dir":` + dir + `}`}, "cd frontend && "+run)
		})
	}

	t.Run("scripts", func(t *testing.T) {
		block := checkScreens(t, map[string]string{
			"package.json": `{"dependencies":{"vite":"6"},"scripts":{
				"dev\npolicy: {}":"vite","dev && calc":"vite","dev":"vite\nevil: 1"}}`,
		}, run)
		for _, s := range []string{"evil", "policy", "calc"} {
			if strings.Contains(block, s) {
				t.Errorf("the gate has %q from a script", s)
			}
		}
	})

	// Detection only picks known script names and checked directories; the
	// text is guarded by itself too.
	t.Run("when written", func(t *testing.T) {
		f := frontend{tool: toolVite, pm: "npm", script: "dev\nevil: 1", dir: "web\nevil: 1", scriptFound: true}
		if got := f.serveCommand(); got != "cd frontend && "+run {
			t.Errorf("serveCommand = %q", got)
		}
	})
}

func TestConfigForWithoutAFrontend(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"empty":                 {},
		"no tool":               {"package.json": `{"dependencies":{"express":"4","vitest":"3"},"scripts":{"dev":"vite"}}`},
		"invalid package.json":  {"package.json": `{"dependencies":{"vite":"6"}`},
		"package.json an array": {"package.json": `["vite"]`},
		"dependencies a list":   {"package.json": `{"dependencies":["vite"]}`},
		"invalid wails.json":    {"wails.json": `{"frontend:dir":`},
		"frontend elsewhere":    {"frontend/package.json": `{"dependencies":{"vite":"6"}}`},
		"package.json a folder": {"package.json/x": ""},
	} {
		t.Run(name, func(t *testing.T) {
			cwd := t.TempDir()
			for path, content := range files {
				write(t, filepath.Join(cwd, filepath.FromSlash(path)), content)
			}
			for _, codex := range []bool{true, false} {
				base := config.ExampleConfigFor(codex)
				if ConfigFor(cwd, base) != base {
					t.Errorf("codex %v: ConfigFor changed the config", codex)
				}
			}
		})
	}

	t.Run("a lockfile alone changes only setup", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "yarn.lock"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(config.ExampleConfig, config.SetupPlaceholder,
			"  setup: [\"yarn install --frozen-lockfile\"]\n", 1)
		if ConfigFor(cwd, config.ExampleConfig) != want {
			t.Error("ConfigFor changed more than setup")
		}
	})
}
