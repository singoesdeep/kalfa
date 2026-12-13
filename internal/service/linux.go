package service

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The systemd side: a user unit in $XDG_CONFIG_HOME/systemd/user, enabled
// for default.target, which the user's service manager reaches when the user
// logs in. install enables it and does not start it.

// unitSpecifiers doubles % (systemd's specifier prefix) in a unit value.
func unitSpecifiers(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// execWord quotes one ExecStart word: backslash and double quote escaped,
// % and $ doubled so systemd expands neither.
func execWord(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s)
	return `"` + s + `"`
}

// envWord quotes one Environment= assignment: backslash and double quote
// escaped, % doubled.
func envWord(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s)
	return `"` + s + `"`
}

// UnitPath is where install writes the unit for repo.
func UnitPath(s System, repo string) string {
	return filepath.Join(s.ConfigHome, "systemd", "user", Name("linux", repo)+".service")
}

// Unit is the systemd user unit install writes.
func Unit(s System, repo string) string {
	log := unitSpecifiers(logPath("linux", repo))
	var b strings.Builder
	b.WriteString("# " + Marker + " for " + repo + ".\n")
	b.WriteString("# kalfa service uninstall removes it.\n")
	b.WriteString("[Unit]\n")
	b.WriteString("Description=" + unitSpecifiers("kalfa "+strings.Join(Args, " ")+" in "+repo) + "\n")
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("WorkingDirectory=" + unitSpecifiers(repo) + "\n")
	if s.Path != "" {
		b.WriteString("Environment=" + envWord("PATH="+s.Path) + "\n")
	}
	b.WriteString("ExecStart=" + execWord(s.Exe) + " " + strings.Join(Args, " ") + "\n")
	b.WriteString("StandardOutput=append:" + log + "\n")
	b.WriteString("StandardError=append:" + log + "\n")
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

func systemctl(s System, args ...string) (string, error) {
	return s.Run("systemctl", append([]string{"--user"}, args...)...)
}

func installLinux(s System, repo string, w io.Writer) error {
	if s.ConfigHome == "" {
		return fmt.Errorf("cannot find the user's configuration directory; nothing was registered")
	}
	name := Name("linux", repo) + ".service"
	path := UnitPath(s, repo)
	exists, ours, err := fileWithMarker(path)
	if err != nil {
		return err
	}
	if exists && !ours {
		return fmt.Errorf("%s exists and was not written by kalfa service install; left it alone", path)
	}
	unit := Unit(s, repo)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", name}} {
		if out, err := systemctl(s, args...); err != nil {
			_ = os.Remove(path)
			_, _ = systemctl(s, "daemon-reload")
			writef(w, "%s failed:\n%s", commandLine("systemctl", append([]string{"--user"}, args...)...), indent(strings.TrimSpace(out)))
			writef(w, "kalfa service needs a running systemd user manager (systemctl --user) and no administrator rights. Nothing was registered.\n")
			return ErrRefused
		}
	}
	writef(w, "Registered systemd user unit %s for %s\n", name, repo)
	writef(w, "  file:     %s\n", path)
	writef(w, "  commands: systemctl --user daemon-reload; systemctl --user enable %s\n", name)
	writef(w, "  starts:   when your user session starts (default.target)\n")
	writef(w, "  log:      %s\n", logPath("linux", repo))
	writef(w, "Unit file:\n%s", indent(unit))
	writef(w, "Remove it with: kalfa service uninstall\n")
	return nil
}

func uninstallLinux(s System, repo string, w io.Writer) error {
	name := Name("linux", repo) + ".service"
	path := UnitPath(s, repo)
	exists, ours, err := fileWithMarker(path)
	if err != nil {
		return err
	}
	if !exists {
		writef(w, "No systemd user unit %s is registered for %s; nothing was removed.\n", name, repo)
		return nil
	}
	if !ours {
		return fmt.Errorf("%s was not written by kalfa service install; left it alone", path)
	}
	if out, err := systemctl(s, "disable", name); err != nil {
		writef(w, "systemctl --user disable %s failed (removing the file anyway):\n%s", name, indent(strings.TrimSpace(out)))
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	_, _ = systemctl(s, "daemon-reload")
	writef(w, "Removed systemd user unit %s (%s)\n", name, path)
	return nil
}

func statusLinux(s System, repo string, w io.Writer) error {
	name := Name("linux", repo) + ".service"
	path := UnitPath(s, repo)
	exists, ours, err := fileWithMarker(path)
	if err != nil {
		return err
	}
	if !exists || !ours {
		writef(w, "Not registered: no systemd user unit %s for %s.\n", name, repo)
		return nil
	}
	writef(w, "Registered: systemd user unit %s for %s\n", name, repo)
	writef(w, "  file:        %s\n", path)
	out, err := systemctl(s, "show", name, "--property=UnitFileState,ActiveState,Result,ExecMainStatus,ExecMainExitTimestamp")
	if err == nil {
		props := map[string]string{}
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
				props[k] = v
			}
		}
		writef(w, "  enabled:     %s\n", props["UnitFileState"])
		writef(w, "  state:       %s\n", props["ActiveState"])
		if props["ExecMainExitTimestamp"] == "" {
			writef(w, "  last result: has not run since the user manager started\n")
		} else {
			writef(w, "  last result: %s, exit status %s, at %s\n", props["Result"], props["ExecMainStatus"], props["ExecMainExitTimestamp"])
		}
	}
	writef(w, "  log:         %s\n", logPath("linux", repo))
	return nil
}
