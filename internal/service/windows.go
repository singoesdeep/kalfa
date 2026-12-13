package service

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// The Task Scheduler side: one task in the root folder, created from an XML
// definition so that a standard user can give it a logon trigger for
// themselves (`schtasks /Create /SC ONLOGON` needs administrator rights), and
// an event trigger on resume from sleep or hibernation where the scheduler
// allows it.

// resumeSubscription is the System log's "the system has returned from a
// low power state" event (Power-Troubleshooter, event 1).
const resumeSubscription = `<QueryList><Query Id="0" Path="System"><Select Path="System">*[System[Provider[@Name='Microsoft-Windows-Power-Troubleshooter'] and EventID=1]]</Select></Query></QueryList>`

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// TaskArguments is the cmd.exe command line the task runs: kalfa with its
// output appended to .kalfa\service.log. cmd strips the outer quotes of /c.
func TaskArguments(exe, repo string) string {
	return `/d /c ""` + exe + `" ` + strings.Join(Args, " ") + ` >> "` + logPath("windows", repo) + `" 2>&1"`
}

// TaskXML is the task definition install registers. withResume adds the
// trigger on resume from sleep or hibernation.
func TaskXML(s System, repo string, withResume bool) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-16"?>` + "\n")
	b.WriteString(`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` + "\n")
	b.WriteString("  <RegistrationInfo>\n")
	b.WriteString("    <Description>" + xmlText(Marker+" for "+repo+": kalfa "+strings.Join(Args, " ")+" at logon. kalfa service uninstall removes it.") + "</Description>\n")
	b.WriteString("  </RegistrationInfo>\n")
	b.WriteString("  <Triggers>\n")
	b.WriteString("    <LogonTrigger>\n")
	b.WriteString("      <Enabled>true</Enabled>\n")
	b.WriteString("      <UserId>" + xmlText(s.User) + "</UserId>\n")
	b.WriteString("    </LogonTrigger>\n")
	if withResume {
		b.WriteString("    <EventTrigger>\n")
		b.WriteString("      <Enabled>true</Enabled>\n")
		b.WriteString("      <Subscription>" + xmlText(resumeSubscription) + "</Subscription>\n")
		b.WriteString("    </EventTrigger>\n")
	}
	b.WriteString("  </Triggers>\n")
	b.WriteString("  <Principals>\n")
	b.WriteString(`    <Principal id="Author">` + "\n")
	b.WriteString("      <UserId>" + xmlText(s.User) + "</UserId>\n")
	b.WriteString("      <LogonType>InteractiveToken</LogonType>\n")
	b.WriteString("      <RunLevel>LeastPrivilege</RunLevel>\n")
	b.WriteString("    </Principal>\n")
	b.WriteString("  </Principals>\n")
	b.WriteString("  <Settings>\n")
	b.WriteString("    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\n")
	b.WriteString("    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>\n")
	b.WriteString("    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>\n")
	b.WriteString("    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>\n")
	b.WriteString("    <Enabled>true</Enabled>\n")
	b.WriteString("  </Settings>\n")
	b.WriteString(`  <Actions Context="Author">` + "\n")
	b.WriteString("    <Exec>\n")
	b.WriteString("      <Command>cmd.exe</Command>\n")
	b.WriteString("      <Arguments>" + xmlText(TaskArguments(s.Exe, repo)) + "</Arguments>\n")
	b.WriteString("      <WorkingDirectory>" + xmlText(repo) + "</WorkingDirectory>\n")
	b.WriteString("    </Exec>\n")
	b.WriteString("  </Actions>\n")
	b.WriteString("</Task>\n")
	return b.String()
}

// utf16File is text as schtasks reads an XML file most reliably: UTF-16LE
// with a byte order mark and CRLF line ends.
func utf16File(text string) []byte {
	text = strings.ReplaceAll(text, "\n", "\r\n")
	units := utf16.Encode([]rune(text))
	out := make([]byte, 2, 2+2*len(units))
	out[0], out[1] = 0xFF, 0xFE
	for _, u := range units {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

// taskXMLPath is where install writes the definition for schtasks to read;
// it is removed once schtasks has answered.
func taskXMLPath(repo string) string {
	return filepath.Join(repo, ".kalfa", "service-task.xml")
}

func installWindows(s System, repo string, w io.Writer) error {
	if s.User == "" {
		return fmt.Errorf("cannot tell which user is logged on; nothing was registered")
	}
	name := Name("windows", repo)
	if existing, err := s.Run("schtasks", "/Query", "/TN", name, "/XML"); err == nil && !strings.Contains(existing, Marker) {
		return fmt.Errorf("scheduled task %s exists and was not made by kalfa service install; left it alone", name)
	}
	xmlPath := taskXMLPath(repo)
	defer os.Remove(xmlPath)
	create := func(withResume bool) (string, string, error) {
		def := TaskXML(s, repo, withResume)
		if err := os.WriteFile(xmlPath, utf16File(def), 0o644); err != nil {
			return def, "", err
		}
		out, err := s.Run("schtasks", "/Create", "/TN", name, "/XML", xmlPath, "/F")
		return def, out, err
	}
	def, out, err := create(true)
	resume := true
	if err != nil {
		firstOut := out
		def, out, err = create(false)
		resume = false
		if err != nil {
			writef(w, "schtasks refused to register %s:\n%s", name, indent(strings.TrimSpace(firstOut)+"\n"+strings.TrimSpace(out)))
			writef(w, "Registering it here would need administrator rights or a changed Task Scheduler policy, which kalfa service does not use. Nothing was registered.\n")
			return ErrRefused
		}
		writef(w, "schtasks refused the trigger on resume from sleep or hibernation for this user:\n%s", indent(strings.TrimSpace(firstOut)))
		writef(w, "Registered the logon trigger only.\n")
	}
	triggers := "at logon of " + s.User
	if resume {
		triggers += "; on resume from sleep or hibernation"
	}
	writef(w, "Registered scheduled task %s for %s\n", name, repo)
	writef(w, "  command:  %s\n", commandLine("schtasks", "/Create", "/TN", name, "/XML", xmlPath, "/F"))
	writef(w, "  triggers: %s\n", triggers)
	writef(w, "  runs:     cmd.exe %s\n", TaskArguments(s.Exe, repo))
	writef(w, "  in:       %s\n", repo)
	writef(w, "  log:      %s\n", logPath("windows", repo))
	writef(w, "Task definition:\n%s", indent(def))
	writef(w, "Remove it with: kalfa service uninstall\n")
	return nil
}

func uninstallWindows(s System, repo string, w io.Writer) error {
	name := Name("windows", repo)
	def, err := s.Run("schtasks", "/Query", "/TN", name, "/XML")
	if err != nil {
		writef(w, "No scheduled task %s is registered for %s; nothing was removed.\n", name, repo)
		return nil
	}
	if !strings.Contains(def, Marker) {
		return fmt.Errorf("scheduled task %s was not made by kalfa service install; left it alone", name)
	}
	if out, err := s.Run("schtasks", "/Delete", "/TN", name, "/F"); err != nil {
		return fmt.Errorf("schtasks could not delete %s: %s", name, strings.TrimSpace(out))
	}
	writef(w, "Removed scheduled task %s (%s)\n", name, commandLine("schtasks", "/Delete", "/TN", name, "/F"))
	return nil
}

// taskResult describes schtasks' Last Result: 0x41303 means the task has
// not run yet, 0x41301 that it is running now.
func taskResult(code string) string {
	switch strings.TrimSpace(code) {
	case "267011":
		return "has not run yet"
	case "267009":
		return "running now"
	case "0":
		return "0 (success)"
	}
	return code
}

func statusWindows(s System, repo string, w io.Writer) error {
	name := Name("windows", repo)
	out, err := s.Run("schtasks", "/Query", "/TN", name, "/V", "/FO", "CSV", "/NH")
	if err != nil {
		writef(w, "Not registered: no scheduled task %s for %s.\n", name, repo)
		return nil
	}
	writef(w, "Registered: scheduled task %s for %s\n", name, repo)
	// Columns by position, because the labels are localized: HostName,
	// TaskName, Next Run Time, Status, Logon Mode, Last Run Time, Last Result.
	r := csv.NewReader(strings.NewReader(strings.TrimSpace(out)))
	r.FieldsPerRecord = -1
	if rec, err := r.Read(); err == nil && len(rec) >= 7 {
		writef(w, "  status:      %s\n", rec[3])
		writef(w, "  last run:    %s\n", rec[5])
		writef(w, "  last result: %s\n", taskResult(rec[6]))
	}
	writef(w, "  log:         %s\n", logPath("windows", repo))
	return nil
}
