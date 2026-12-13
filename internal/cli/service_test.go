package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/service"
)

// kalfa service on a stubbed Linux: the unit lands under the stub's config
// directory and the only system tool run is the recorded stand-in for
// systemctl, so nothing is registered for real.
func TestServiceCLI(t *testing.T) {
	repo := realTempDir(t)
	home := realTempDir(t)
	var calls []string
	sys := &service.System{
		GOOS:       "linux",
		Exe:        "/usr/local/bin/kalfa",
		Home:       home,
		ConfigHome: filepath.Join(home, ".config"),
		Run: func(name string, args ...string) (string, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return "", nil
		},
	}
	run := func(args ...string) (string, string, int) {
		var out, errOut bytes.Buffer
		code := Run(context.Background(), args, Env{Cwd: repo, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Service: sys})
		return out.String(), errOut.String(), code
	}
	name := service.Name("linux", repo) + ".service"

	if out, _, code := run("service", "status"); code != 0 || !strings.HasPrefix(out, "Not registered:") {
		t.Fatalf("status before install: %d %s", code, out)
	}
	out, stderr, code := run("service", "install")
	if code != 0 || !strings.Contains(out, "Registered systemd user unit "+name) || !strings.Contains(out, `ExecStart="/usr/local/bin/kalfa" auto --resume --if-needed`) {
		t.Fatalf("install: %d %s %s", code, out, stderr)
	}
	if out, _, code := run("service", "status"); code != 0 || !strings.HasPrefix(out, "Registered:") {
		t.Fatalf("status after install: %d %s", code, out)
	}
	if out, _, code := run("service", "uninstall"); code != 0 || !strings.HasPrefix(out, "Removed systemd user unit "+name) {
		t.Fatalf("uninstall: %d %s", code, out)
	}
	for _, c := range calls {
		if !strings.HasPrefix(c, "systemctl --user ") {
			t.Errorf("unexpected system call %q", c)
		}
	}

	sys.GOOS = "plan9"
	if _, stderr, code := run("service", "install"); code != 1 || !strings.HasPrefix(stderr, "kalfa: kalfa service supports") {
		t.Errorf("unsupported platform: %d %q", code, stderr)
	}
}
