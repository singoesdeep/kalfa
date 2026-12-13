package service

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The launchd side: a LaunchAgent plist in ~/Library/LaunchAgents with
// RunAtLoad, which launchd loads, and so runs, when the user logs in.
// install writes the plist and does not load it, so nothing runs now.

// PlistPath is where install writes the LaunchAgent for repo.
func PlistPath(s System, repo string) string {
	return filepath.Join(s.Home, "Library", "LaunchAgents", Name("darwin", repo)+".plist")
}

// Plist is the LaunchAgent install writes.
func Plist(s System, repo string) string {
	log := xmlText(logPath("darwin", repo))
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<!-- " + Marker + " for " + strings.ReplaceAll(repo, "--", "- -") + ". kalfa service uninstall removes it. -->\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("  <key>Label</key>\n")
	b.WriteString("  <string>" + Name("darwin", repo) + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n")
	b.WriteString("  <array>\n")
	b.WriteString("    <string>" + xmlText(s.Exe) + "</string>\n")
	for _, a := range Args {
		b.WriteString("    <string>" + a + "</string>\n")
	}
	b.WriteString("  </array>\n")
	b.WriteString("  <key>WorkingDirectory</key>\n")
	b.WriteString("  <string>" + xmlText(repo) + "</string>\n")
	if s.Path != "" {
		b.WriteString("  <key>EnvironmentVariables</key>\n")
		b.WriteString("  <dict>\n")
		b.WriteString("    <key>PATH</key>\n")
		b.WriteString("    <string>" + xmlText(s.Path) + "</string>\n")
		b.WriteString("  </dict>\n")
	}
	b.WriteString("  <key>RunAtLoad</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>StandardOutPath</key>\n")
	b.WriteString("  <string>" + log + "</string>\n")
	b.WriteString("  <key>StandardErrorPath</key>\n")
	b.WriteString("  <string>" + log + "</string>\n")
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return b.String()
}

func launchdTarget(s System, repo string) string {
	return "gui/" + strconv.Itoa(s.UID) + "/" + Name("darwin", repo)
}

func installDarwin(s System, repo string, w io.Writer) error {
	if s.Home == "" {
		return fmt.Errorf("cannot find the user's home directory; nothing was registered")
	}
	path := PlistPath(s, repo)
	exists, ours, err := fileWithMarker(path)
	if err != nil {
		return err
	}
	if exists && !ours {
		return fmt.Errorf("%s exists and was not written by kalfa service install; left it alone", path)
	}
	plist := Plist(s, repo)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return err
	}
	writef(w, "Registered LaunchAgent %s for %s\n", Name("darwin", repo), repo)
	writef(w, "  file:   %s\n", path)
	writef(w, "  starts: when you log in (RunAtLoad); launchd loads it at your next login\n")
	writef(w, "  log:    %s\n", logPath("darwin", repo))
	writef(w, "LaunchAgent plist:\n%s", indent(plist))
	writef(w, "Remove it with: kalfa service uninstall\n")
	return nil
}

func uninstallDarwin(s System, repo string, w io.Writer) error {
	name := Name("darwin", repo)
	path := PlistPath(s, repo)
	exists, ours, err := fileWithMarker(path)
	if err != nil {
		return err
	}
	if !exists {
		writef(w, "No LaunchAgent %s is registered for %s; nothing was removed.\n", name, repo)
		return nil
	}
	if !ours {
		return fmt.Errorf("%s was not written by kalfa service install; left it alone", path)
	}
	target := launchdTarget(s, repo)
	if _, err := s.Run("launchctl", "print", target); err == nil {
		if out, err := s.Run("launchctl", "bootout", target); err != nil {
			writef(w, "launchctl bootout %s failed (removing the file anyway):\n%s", target, indent(strings.TrimSpace(out)))
		}
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	writef(w, "Removed LaunchAgent %s (%s)\n", name, path)
	return nil
}

func statusDarwin(s System, repo string, w io.Writer) error {
	name := Name("darwin", repo)
	path := PlistPath(s, repo)
	exists, ours, err := fileWithMarker(path)
	if err != nil {
		return err
	}
	if !exists || !ours {
		writef(w, "Not registered: no LaunchAgent %s for %s.\n", name, repo)
		return nil
	}
	writef(w, "Registered: LaunchAgent %s for %s\n", name, repo)
	writef(w, "  file:        %s\n", path)
	out, err := s.Run("launchctl", "print", launchdTarget(s, repo))
	switch {
	case err != nil:
		writef(w, "  last result: not loaded yet; launchd loads it at your next login\n")
	default:
		result := "has not run yet"
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) == "last exit code" {
				result = "exit code " + strings.TrimSpace(v)
			}
		}
		writef(w, "  last result: %s\n", result)
	}
	writef(w, "  log:         %s\n", logPath("darwin", repo))
	return nil
}
