package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// stub stands in for schtasks, systemctl and launchctl: it records every
// call and answers from a table keyed by the command line's prefix. A call
// with no answer succeeds with no output. The XML schtasks is handed is read
// while the call runs, since install removes it afterwards.
type stub struct {
	calls   []string
	answers map[string]answer
	xml     []string
}

type answer struct {
	out string
	err bool
}

func (s *stub) run(name string, args ...string) (string, error) {
	line := commandLine(name, args...)
	s.calls = append(s.calls, line)
	if name == "schtasks" && len(args) > 4 && args[0] == "/Create" {
		data, err := os.ReadFile(args[4])
		if err == nil {
			s.xml = append(s.xml, decodeUTF16(data))
		}
	}
	best := ""
	for prefix := range s.answers {
		if strings.HasPrefix(line, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best == "" {
		return "", nil
	}
	a := s.answers[best]
	if a.err {
		return a.out, errors.New("exit status 1")
	}
	return a.out, nil
}

func decodeUTF16(b []byte) string {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE {
		return "not UTF-16LE with a BOM"
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 2; i+1 < len(b); i += 2 {
		units = append(units, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return strings.ReplaceAll(string(utf16.Decode(units)), "\r\n", "\n")
}

func system(t *testing.T, goos string, st *stub) System {
	t.Helper()
	home := t.TempDir()
	return System{
		GOOS:       goos,
		Exe:        filepath.Join(home, "bin", "kalfa"),
		Home:       home,
		ConfigHome: filepath.Join(home, ".config"),
		User:       `HOST\dev`,
		UID:        501,
		Path:       "/usr/local/bin:/usr/bin",
		Run:        st.run,
	}
}

func fill(template string, pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(template)
}

func TestNameDiffersPerRepository(t *testing.T) {
	for _, goos := range []string{"windows", "linux", "darwin"} {
		a := Name(goos, filepath.Join("work", "one"))
		b := Name(goos, filepath.Join("work", "two"))
		if a == b {
			t.Errorf("%s: both repositories are named %s", goos, a)
		}
		if !strings.HasPrefix(a, "kalfa-auto-") || len(a) != len("kalfa-auto-")+10 {
			t.Errorf("%s: name %q is not kalfa-auto-<10 hex digits>", goos, a)
		}
		if Name(goos, filepath.Join("work", "one")+string(filepath.Separator)) != a {
			t.Errorf("%s: a trailing separator changes the name", goos)
		}
	}
	if Name("windows", `C:\Work\Repo`) != Name("windows", `c:\work\repo`) {
		t.Error("windows: the name depends on the path's case")
	}
}

const wantTaskXML = `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Written by kalfa service install for REPO: kalfa auto --resume --if-needed at logon. kalfa service uninstall removes it.</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>HOST\dev</UserId>
    </LogonTrigger>
RESUME  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>HOST\dev</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>cmd.exe</Command>
      <Arguments>/d /c &#34;&#34;EXE&#34; auto --resume --if-needed &gt;&gt; &#34;REPO\.kalfa\service.log&#34; 2&gt;&amp;1&#34;</Arguments>
      <WorkingDirectory>REPO</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`

const resumeTrigger = `    <EventTrigger>
      <Enabled>true</Enabled>
      <Subscription>&lt;QueryList&gt;&lt;Query Id=&#34;0&#34; Path=&#34;System&#34;&gt;&lt;Select Path=&#34;System&#34;&gt;*[System[Provider[@Name=&#39;Microsoft-Windows-Power-Troubleshooter&#39;] and EventID=1]]&lt;/Select&gt;&lt;/Query&gt;&lt;/QueryList&gt;</Subscription>
    </EventTrigger>
`

func TestWindowsInstall(t *testing.T) {
	t.Run("registers a logon and resume task from XML with schtasks", func(t *testing.T) {
		st := &stub{answers: noTask}
		sys := system(t, "windows", st)
		repo := t.TempDir()
		var out bytes.Buffer
		if err := Install(sys, repo, &out); err != nil {
			t.Fatalf("install: %v\n%s", err, out.String())
		}
		name := Name("windows", repo)
		xmlPath := filepath.Join(repo, ".kalfa", "service-task.xml")
		wantCall := `schtasks /Create /TN ` + name + ` /XML ` + quoteIfSpaced(xmlPath) + ` /F`
		if want := []string{"schtasks /Query /TN " + name + " /XML", wantCall}; strings.Join(st.calls, "\n") != strings.Join(want, "\n") {
			t.Fatalf("calls %q, want %q", st.calls, want)
		}
		want := fill(wantTaskXML, "RESUME", resumeTrigger, "REPO", repo, "EXE", sys.Exe)
		if len(st.xml) != 1 || st.xml[0] != want {
			t.Fatalf("task XML:\n%s\nwant:\n%s", strings.Join(st.xml, "\n----\n"), want)
		}
		if _, err := os.Stat(xmlPath); !os.IsNotExist(err) {
			t.Errorf("the XML file was left behind: %v", err)
		}
		for _, s := range []string{"Registered scheduled task " + name, wantCall, "at logon of HOST\\dev; on resume from sleep or hibernation", want[:40]} {
			if !strings.Contains(out.String(), s) {
				t.Errorf("output lacks %q:\n%s", s, out.String())
			}
		}
	})

	t.Run("falls back to the logon trigger alone when the resume trigger is refused", func(t *testing.T) {
		st := &stub{answers: noTask}
		refusedOnce := false
		sys := system(t, "windows", st)
		sys.Run = func(name string, args ...string) (string, error) {
			out, err := st.run(name, args...)
			if name == "schtasks" && args[0] == "/Create" && !refusedOnce {
				refusedOnce = true
				return "ERROR: Access is denied.", errors.New("exit status 1")
			}
			return out, err
		}
		repo := t.TempDir()
		var out bytes.Buffer
		if err := Install(sys, repo, &out); err != nil {
			t.Fatalf("install: %v\n%s", err, out.String())
		}
		if len(st.xml) != 2 || st.xml[1] != fill(wantTaskXML, "RESUME", "", "REPO", repo, "EXE", sys.Exe) {
			t.Fatalf("second XML:\n%s", strings.Join(st.xml, "\n----\n"))
		}
		if !strings.Contains(out.String(), "Registered the logon trigger only.") || strings.Contains(out.String(), "; on resume") {
			t.Errorf("output:\n%s", out.String())
		}
	})

	t.Run("says administrator rights would be needed and registers nothing when refused", func(t *testing.T) {
		st := &stub{answers: map[string]answer{"schtasks /Query": {err: true}, "schtasks /Create": {out: "ERROR: Access is denied.", err: true}}}
		sys := system(t, "windows", st)
		repo := t.TempDir()
		var out bytes.Buffer
		if err := Install(sys, repo, &out); !errors.Is(err, ErrRefused) {
			t.Fatalf("install: %v", err)
		}
		if !strings.Contains(out.String(), "administrator rights") || !strings.Contains(out.String(), "Nothing was registered.") {
			t.Errorf("output:\n%s", out.String())
		}
		for _, c := range st.calls {
			if !strings.HasPrefix(c, "schtasks /Create") && !strings.HasPrefix(c, "schtasks /Query") {
				t.Errorf("unexpected call %q", c)
			}
		}
	})

	t.Run("leaves a same-named task it did not make", func(t *testing.T) {
		st := &stub{answers: map[string]answer{"schtasks /Query": {out: "<Task><Description>someone else's</Description></Task>"}}}
		if err := Install(system(t, "windows", st), t.TempDir(), &bytes.Buffer{}); err == nil {
			t.Fatal("install overwrote a foreign task")
		}
		for _, c := range st.calls {
			if strings.Contains(c, "/Create") {
				t.Errorf("created: %q", c)
			}
		}
	})

	t.Run("refuses a go run build", func(t *testing.T) {
		st := &stub{}
		sys := system(t, "windows", st)
		sys.Exe = filepath.Join(os.TempDir(), "go-build123", "b001", "exe", "kalfa.exe")
		if err := Install(sys, t.TempDir(), &bytes.Buffer{}); err == nil || len(st.calls) != 0 {
			t.Fatalf("err %v, calls %q", err, st.calls)
		}
	})
}

func quoteIfSpaced(s string) string { return commandLine("x", s)[2:] }

func TestWindowsUninstallAndStatus(t *testing.T) {
	repo := t.TempDir()
	name := Name("windows", repo)
	ours := "<Task><Description>" + Marker + " for " + repo + "</Description></Task>"

	t.Run("status reports not registered", func(t *testing.T) {
		st := &stub{answers: map[string]answer{"schtasks /Query": {out: "ERROR: The system cannot find the file specified.", err: true}}}
		var out bytes.Buffer
		if err := Status(system(t, "windows", st), repo, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(out.String(), "Not registered: no scheduled task "+name) {
			t.Errorf("output:\n%s", out.String())
		}
	})

	t.Run("status reports registered and the last result", func(t *testing.T) {
		csvLine := `"HOST","\` + name + `","N/A","Ready","Interactive only","13.12.2026 08:01:02","0","HOST\dev","cmd.exe"`
		st := &stub{answers: map[string]answer{"schtasks /Query /TN " + name + " /V /FO CSV /NH": {out: "\r\n" + csvLine + "\r\n"}}}
		var out bytes.Buffer
		if err := Status(system(t, "windows", st), repo, &out); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"Registered: scheduled task " + name, "last run:    13.12.2026 08:01:02", "last result: 0 (success)", `.kalfa\service.log`} {
			if !strings.Contains(out.String(), s) {
				t.Errorf("output lacks %q:\n%s", s, out.String())
			}
		}
	})

	t.Run("uninstall deletes only its own task", func(t *testing.T) {
		st := &stub{answers: map[string]answer{"schtasks /Query /TN " + name + " /XML": {out: ours}}}
		var out bytes.Buffer
		if err := Uninstall(system(t, "windows", st), repo, &out); err != nil {
			t.Fatal(err)
		}
		want := []string{"schtasks /Query /TN " + name + " /XML", "schtasks /Delete /TN " + name + " /F"}
		if strings.Join(st.calls, "\n") != strings.Join(want, "\n") {
			t.Errorf("calls %q, want %q", st.calls, want)
		}
	})

	t.Run("uninstall leaves a task it did not make", func(t *testing.T) {
		st := &stub{answers: map[string]answer{"schtasks /Query": {out: "<Task><Description>someone else's</Description></Task>"}}}
		if err := Uninstall(system(t, "windows", st), repo, &bytes.Buffer{}); err == nil {
			t.Fatal("uninstall removed a foreign task")
		}
		for _, c := range st.calls {
			if strings.Contains(c, "/Delete") {
				t.Errorf("deleted: %q", c)
			}
		}
	})

	t.Run("uninstall with nothing registered removes nothing", func(t *testing.T) {
		st := &stub{answers: map[string]answer{"schtasks /Query": {err: true}}}
		var out bytes.Buffer
		if err := Uninstall(system(t, "windows", st), repo, &out); err != nil {
			t.Fatal(err)
		}
		if len(st.calls) != 1 || !strings.Contains(out.String(), "nothing was removed") {
			t.Errorf("calls %q, output %s", st.calls, out.String())
		}
	})
}

const wantUnit = `# Written by kalfa service install for REPO.
# kalfa service uninstall removes it.
[Unit]
Description=kalfa auto --resume --if-needed in REPO

[Service]
Type=simple
WorkingDirectory=REPO
Environment="PATH=/usr/local/bin:/usr/bin"
ExecStart="EXE" auto --resume --if-needed
StandardOutput=append:REPO/.kalfa/service.log
StandardError=append:REPO/.kalfa/service.log

[Install]
WantedBy=default.target
`

func TestLinux(t *testing.T) {
	st := &stub{}
	sys := system(t, "linux", st)
	sys.Exe = "/home/dev/go/bin/kalfa"
	repo := t.TempDir()
	other := t.TempDir()
	name := Name("linux", repo) + ".service"
	var out bytes.Buffer

	var status bytes.Buffer
	if err := Status(sys, repo, &status); err != nil || !strings.HasPrefix(status.String(), "Not registered:") {
		t.Fatalf("status before install: %v %s", err, status.String())
	}

	if err := Install(sys, repo, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	if err := Install(sys, other, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	unitPath := filepath.Join(sys.ConfigHome, "systemd", "user", name)
	data, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := fill(wantUnit, "REPO", repo, "EXE", sys.Exe); string(data) != want {
		t.Fatalf("unit:\n%s\nwant:\n%s", data, want)
	}
	wantCalls := []string{"systemctl --user daemon-reload", "systemctl --user enable " + name}
	if strings.Join(st.calls[:2], "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("calls %q, want %q", st.calls[:2], wantCalls)
	}
	if !strings.Contains(out.String(), unitPath) || !strings.Contains(out.String(), "Registered systemd user unit "+name) {
		t.Errorf("output:\n%s", out.String())
	}

	st.answers = map[string]answer{"systemctl --user show " + name: {out: "UnitFileState=enabled\nActiveState=inactive\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=Sun 2026-12-13 08:01:02 UTC\n"}}
	status.Reset()
	if err := Status(sys, repo, &status); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Registered: systemd user unit " + name, "enabled:     enabled", "last result: success, exit status 0, at Sun 2026-12-13 08:01:02 UTC"} {
		if !strings.Contains(status.String(), s) {
			t.Errorf("status lacks %q:\n%s", s, status.String())
		}
	}

	foreign := filepath.Join(sys.ConfigHome, "systemd", "user", "other.service")
	if err := os.WriteFile(foreign, []byte("[Service]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st.calls = nil
	if err := Uninstall(sys, repo, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Errorf("unit still there: %v", err)
	}
	for _, kept := range []string{foreign, UnitPath(sys, other)} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("uninstall removed %s: %v", kept, err)
		}
	}
	if want := []string{"systemctl --user disable " + name, "systemctl --user daemon-reload"}; strings.Join(st.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("uninstall calls %q, want %q", st.calls, want)
	}
	status.Reset()
	if err := Status(sys, repo, &status); err != nil || !strings.HasPrefix(status.String(), "Not registered:") {
		t.Errorf("status after uninstall: %v %s", err, status.String())
	}

	// A unit of the same name that install did not write is left alone.
	if err := os.WriteFile(unitPath, []byte("[Service]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(sys, repo, &bytes.Buffer{}); err == nil {
		t.Error("uninstall removed a unit it did not write")
	}
	if err := Install(sys, repo, &bytes.Buffer{}); err == nil {
		t.Error("install overwrote a unit it did not write")
	}
}

func TestLinuxInstallRefusedLeavesNothing(t *testing.T) {
	st := &stub{answers: map[string]answer{"systemctl --user enable": {out: "Failed to connect to bus", err: true}}}
	sys := system(t, "linux", st)
	repo := t.TempDir()
	var out bytes.Buffer
	if err := Install(sys, repo, &out); !errors.Is(err, ErrRefused) {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(UnitPath(sys, repo)); !os.IsNotExist(err) {
		t.Errorf("unit left behind: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing was registered.") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestUnitEscapesSpecifiers(t *testing.T) {
	sys := System{Exe: `/opt/100% "k"/kalfa`, Path: `/opt/50%/bin`}
	unit := Unit(sys, "/home/dev/50%")
	for _, s := range []string{`Environment="PATH=/opt/50%%/bin"`, `ExecStart="/opt/100%% \"k\"/kalfa" auto`, "WorkingDirectory=/home/dev/50%%\n", "append:/home/dev/50%%/.kalfa/service.log"} {
		if !strings.Contains(unit, s) {
			t.Errorf("unit lacks %q:\n%s", s, unit)
		}
	}
}

const wantPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by kalfa service install for REPO. kalfa service uninstall removes it. -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>NAME</string>
  <key>ProgramArguments</key>
  <array>
    <string>EXE</string>
    <string>auto</string>
    <string>--resume</string>
    <string>--if-needed</string>
  </array>
  <key>WorkingDirectory</key>
  <string>REPO</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/usr/local/bin:/usr/bin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>StandardOutPath</key>
  <string>REPO/.kalfa/service.log</string>
  <key>StandardErrorPath</key>
  <string>REPO/.kalfa/service.log</string>
</dict>
</plist>
`

func TestDarwin(t *testing.T) {
	st := &stub{}
	sys := system(t, "darwin", st)
	sys.Exe = "/Users/dev/go/bin/kalfa"
	repo := t.TempDir()
	other := t.TempDir()
	name := Name("darwin", repo)
	var out bytes.Buffer
	if err := Install(sys, repo, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	if err := Install(sys, other, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(st.calls) != 0 {
		t.Errorf("install ran %q; it only writes the plist", st.calls)
	}
	plistPath := filepath.Join(sys.Home, "Library", "LaunchAgents", name+".plist")
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := fill(wantPlist, "REPO", repo, "EXE", sys.Exe, "NAME", name); string(data) != want {
		t.Fatalf("plist:\n%s\nwant:\n%s", data, want)
	}
	if !strings.Contains(out.String(), plistPath) {
		t.Errorf("output:\n%s", out.String())
	}

	target := "gui/501/" + name
	st.answers = map[string]answer{"launchctl print " + target: {out: "\tstate = not running\n\tlast exit code = 3\n"}}
	var status bytes.Buffer
	if err := Status(sys, repo, &status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status.String(), "Registered: LaunchAgent "+name) || !strings.Contains(status.String(), "last result: exit code 3") {
		t.Errorf("status:\n%s", status.String())
	}

	st.calls = nil
	if err := Uninstall(sys, repo, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"launchctl print " + target, "launchctl bootout " + target}; strings.Join(st.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("uninstall calls %q, want %q", st.calls, want)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Errorf("plist still there: %v", err)
	}
	if _, err := os.Stat(PlistPath(sys, other)); err != nil {
		t.Errorf("uninstall removed the other repository's plist: %v", err)
	}
	status.Reset()
	if err := Status(sys, repo, &status); err != nil || !strings.HasPrefix(status.String(), "Not registered:") {
		t.Errorf("status after uninstall: %v %s", err, status.String())
	}
}

// noTask is schtasks with no task of the name registered yet.
var noTask = map[string]answer{"schtasks /Query": {out: "ERROR: The system cannot find the file specified.", err: true}}
