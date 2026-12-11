package cli

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func buildInfo(mainVersion string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Path: "github.com/singoesdeep/kalfa", Version: mainVersion}}, true
	}
}

// vcsBuildInfo is what a go build inside a git checkout stamps.
func vcsBuildInfo(mainVersion string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			Main: debug.Module{Path: "github.com/singoesdeep/kalfa", Version: mainVersion},
			Settings: []debug.BuildSetting{
				{Key: "vcs", Value: "git"},
				{Key: "vcs.revision", Value: "3f7537b156bf1036f108878aefe852a73578d506"},
				{Key: "vcs.modified", Value: "false"},
			},
		}, true
	}
}

func TestSelectVersion(t *testing.T) {
	noInfo := func() (*debug.BuildInfo, bool) { return nil, false }
	cases := []struct {
		name    string
		ldflags string
		info    func() (*debug.BuildInfo, bool)
		want    string
	}{
		{"ldflags wins over the module version", "0.1.0", buildInfo("v0.2.0"), "0.1.0"},
		{"ldflags with a v prefix", "v0.1.0", noInfo, "0.1.0"},
		{"ldflags pre-release", "1.2.3-rc.1", buildInfo("(devel)"), "1.2.3-rc.1"},
		{"go install module version", "", buildInfo("v0.1.0"), "0.1.0"},
		{"go install pseudo-version", "", buildInfo("v0.0.0-20261211220156-abcdef012345"), "0.0.0-20261211220156-abcdef012345"},
		{"git checkout build pseudo-version", "", vcsBuildInfo("v0.0.0-20261211220156-abcdef012345+dirty"), "dev"},
		{"git checkout build at a tag", "", vcsBuildInfo("v0.1.0"), "dev"},
		{"ldflags wins over a git checkout build", "0.2.0", vcsBuildInfo("v0.1.0"), "0.2.0"},
		{"v not before a digit is kept", "vendor", noInfo, "vendor"},
		{"devel is not a version", "", buildInfo("(devel)"), "dev"},
		{"empty module version", "", buildInfo(""), "dev"},
		{"no build info", "", noInfo, "dev"},
		{"nil reader", "", nil, "dev"},
		{"blank ldflags falls through", "  ", buildInfo("v0.3.0"), "0.3.0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := selectVersion(c.ldflags, c.info); got != c.want {
				t.Errorf("selectVersion(%q) = %q, want %q", c.ldflags, got, c.want)
			}
		})
	}
}

// TestVersionFromBuild builds cmd/kalfa the way release.yml does, and with a
// plain go build in this checkout, and checks what --version prints.
func TestVersionFromBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	t.Parallel()
	goTool, err := exec.LookPath("go")
	if err != nil {
		goTool = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := func(name string) string {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		return filepath.Join(dir, name)
	}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"ldflags", []string{"-trimpath", "-ldflags", "-X github.com/singoesdeep/kalfa/internal/cli.Version=0.1.0"}, "0.1.0"},
		{"plain", nil, "dev"},
	}
	for _, c := range cases {
		out := exe("kalfa-" + c.name)
		args := append([]string{"build", "-o", out}, c.args...)
		build := exec.Command(goTool, append(args, "./cmd/kalfa")...)
		build.Dir = root
		build.Env = append(build.Environ(), "CGO_ENABLED=0")
		if b, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%s: go build: %v\n%s", c.name, err, b)
		}
		b, err := exec.Command(out, "--version").Output()
		if err != nil {
			t.Fatalf("%s: --version: %v", c.name, err)
		}
		if got := strings.TrimRight(string(b), "\r\n"); got != c.want {
			t.Errorf("%s: --version printed %q, want %q", c.name, got, c.want)
		}
	}
}
