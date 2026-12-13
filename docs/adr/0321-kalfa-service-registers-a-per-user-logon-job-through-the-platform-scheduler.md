# 0321. `kalfa service` registers a per-user logon job through each platform's own scheduler, named by a hash of the repository path, removable only by its marker, and adds `service` to the frozen root help golden

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context
HANDOFF H3 asks for `kalfa service install|uninstall|status`: a per-user job
that runs `kalfa auto --resume --if-needed` in the repository at logon (and on
Windows on resume from hibernation if the scheduler allows it without
administrator rights), output to `.kalfa/service.log`, a name holding a short
hash of the repository path, never needing administrator rights. It leaves
open how each scheduler is driven, what the name is exactly, how uninstall
knows what install made, what status reads, and whether install starts the
job. Adding a command also changes the root help page, which ADR 0307 froze
as a parity golden.

## Decision
- **Package.** `internal/service` holds pure builders (task XML, unit text,
  plist text) keyed by a `GOOS` string, not build tags, so all three
  platforms are tested on any host. Everything that touches the machine goes
  through `service.System` (GOOS, executable, home, `XDG_CONFIG_HOME`, user,
  uid, a `Runner` that runs `schtasks`/`systemctl`/`launchctl` by name from
  PATH). `cli.Env.Service` injects it; nil means `service.Real()`.
- **Name.** `kalfa-auto-` + the first 10 hex digits of SHA-256 of the
  cleaned absolute repository path (lower-cased on Windows). The repository
  is `env.Cwd`, like every other command. The same name is the task name,
  the unit name (`<name>.service`) and the launchd label.
- **Executable.** `os.Executable()` with symlinks resolved. A path inside a
  `go-build` directory (`go run`) is refused, since it is deleted on exit.
- **Windows.** `schtasks /Create /TN <name> /XML <repo>\.kalfa\service-task.xml /F`,
  in the root task folder. The XML (UTF-16LE with BOM, CRLF; deleted after
  schtasks answers) has a `LogonTrigger` for the current user (`DOMAIN\name`)
  — `/SC ONLOGON` would need administrator rights — and an `EventTrigger` on
  System/Power-Troubleshooter event 1 (resume from sleep or hibernation).
  Principal `InteractiveToken`, `LeastPrivilege`. Settings set explicitly:
  `IgnoreNew`, runs and keeps running on battery, `ExecutionTimeLimit PT0S`
  (the 72-hour default would kill an overnight chain). The action is
  `cmd.exe /d /c ""<exe>" auto --resume --if-needed >> "<repo>\.kalfa\service.log" 2>&1"`
  with the repository as working directory. Before creating, install queries
  the name and refuses to overwrite a task without the marker. If schtasks refuses, install
  retries once without the event trigger and says so; if that is refused
  too, it prints schtasks' output and that administrator rights or a policy
  change would be needed, registers nothing and exits 1.
- **Linux.** `$XDG_CONFIG_HOME/systemd/user/<name>.service` (else
  `~/.config/...`), `Type=simple` (a oneshot would hit the 90 s start
  timeout), `WorkingDirectory`, quoted `ExecStart` (`%` and `$` doubled),
  `Environment="PATH=<PATH at install>"`,
  `StandardOutput=`/`StandardError=append:<log>`, `WantedBy=default.target`;
  then `systemctl --user daemon-reload` and `systemctl --user enable`. If
  either fails the file is removed and nothing stays registered.
- **macOS.** `~/Library/LaunchAgents/<name>.plist` with `ProgramArguments`,
  `WorkingDirectory`, `EnvironmentVariables` with the `PATH` at install,
  `RunAtLoad`, `StandardOutPath`/`StandardErrorPath`.
  install writes the plist and does not `launchctl bootstrap` it.
- **Install never runs the job now.** On every platform the job first runs
  at the next logon (or resume). `install` prints the command(s), the file
  path and the full definition it registered.
- **Uninstall removes only what install made.** Every definition carries the
  line `Written by kalfa service install`. uninstall looks only at this
  repository's name and deletes it only if the marker is there (Windows:
  `schtasks /Query /TN <name> /XML` then `/Delete /TN <name> /F`; Linux:
  `disable`, remove the file, `daemon-reload`; macOS: `launchctl bootout
  gui/<uid>/<name>` if loaded, remove the file). A same-named definition
  without the marker is refused by install and uninstall alike. Nothing
  registered is not an error. `.kalfa/service.log` is never removed.
- **Status.** Windows: `schtasks /Query /TN <name> /V /FO CSV /NH`, read by
  column position (status, last run time, last result), because the labels
  are localized; 0x41303 prints as "has not run yet". Linux: the unit file
  with the marker, then `systemctl --user show` for `UnitFileState`,
  `ActiveState`, `Result`, `ExecMainStatus`, `ExecMainExitTimestamp`. macOS:
  the plist with the marker, then `launchctl print`'s `last exit code`.
- **Panel.** The three subcommands are panel exclusions: changing the user's
  scheduler stays with the CLI.
- **Goldens.** Per ADR 0307 a golden changes only with an intended Go
  behaviour change and a record saying so: this record adds the `service`
  line to `testdata/parity/cli/help/kalfa.txt` and to the root help pages in
  `testdata/parity/cli/errors/expected.json`, and adds the
  `kalfa-service*.txt` help goldens. Nothing else in them changes.

## Consequences
- Several repositories each get their own job; moving a repository (or the
  kalfa binary) needs `kalfa service uninstall` before and `install` after.
- On Windows the task runs `cmd.exe` with an interactive token, so a console
  window stays open for the whole resumed run, and closing it ends the run
  (which stays resumable). It is what redirects output without a new kalfa
  flag; a hidden, non-interactive (S4U) task would need rights a standard
  user usually lacks.
- On Linux and macOS the job carries only the `PATH` install ran with (systemd
  and launchd would give a minimal one without `claude`, `codex` or gate
  tools). No other variable is carried: API keys and the like must come from
  where the CLIs read them themselves. A PATH changed later needs a reinstall.
- Whether a standard user may create the Windows event trigger depends on
  the machine's policy; the fallback keeps the logon trigger and says what
  was dropped. The exact refusal text is schtasks', in the user's language.
- On macOS `status` says "not loaded yet" until the next login, since
  install does not bootstrap the agent; on Linux the unit runs only when the
  user's systemd manager starts (login, or boot with lingering enabled).
- Tests never register anything: every system tool goes through the
  injected `Runner`, and every file goes under a temporary home.

## Alternatives considered
- **`schtasks /Create /SC ONLOGON /TR ...`.** One command line, but a logon
  trigger created that way needs administrator rights for a standard user.
- **A manifest file in `.kalfa/` recording what install made.** Deleting
  `.kalfa` would orphan the job; the marker inside the definition travels
  with it.
- **Bootstrapping the LaunchAgent / starting the unit at install.** It would
  run `kalfa auto --resume --if-needed` immediately, which install should not
  do as a side effect; the job's purpose is the next logon.
- **Build-tagged per-platform files.** The gate runs on Windows, so the Linux
  and macOS paths would go untested.
