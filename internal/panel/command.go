package panel

// command.go is the port of src/panel/command.ts: `kalfa panel`, which serves
// the panel until its context is cancelled and then closes it.

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strconv"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// DEFAULT_PANEL_PORT is the port `kalfa panel` listens on without --port.
const DEFAULT_PANEL_PORT = 4517

// portPattern is /^\d{1,5}$/; \d is ASCII in both JavaScript and Go.
var portPattern = regexp.MustCompile(`^\d{1,5}$`)

// ParsePort is --port as a number from 0 to 65535, and false when it is not
// one (parsePort's undefined). The pattern applies after String.prototype.trim
// (jsstr.Trim).
func ParsePort(value string) (int, bool) {
	trimmed := jsstr.Trim(value)
	if !portPattern.MatchString(trimmed) {
		return 0, false
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n > 65535 {
		return 0, false
	}
	return n, true
}

// CommandOptions configure RunPanelCommand (PanelCommandOptions). Every field
// but Port, Write and OnListening is passed to NewServer as ServerOptions'
// field of the same name.
type CommandOptions struct {
	Cwd string
	// Port is as typed after --port.
	Port     string
	StateDir string
	Version  string
	Token    string
	Clock    Clock
	CLI      CliInvocation
	Spawner  Spawner
	UI       fs.FS
	Routes   func(*Context) []Route
	// Write receives each line the command prints; a refusal starts with
	// 'kalfa: '.
	Write func(text string)
	// OnListening is called once the server is listening; tests use it to
	// reach the server.
	OnListening func(*Server)
}

// RunPanelCommand is `kalfa panel`: serve the panel until ctx is done, then
// close it, and return the exit code. Closing the panel never touches a run —
// a run started from it was spawned detached and outlives it. A listen error
// other than a taken port, which the TypeScript throws, is written as
// 'kalfa: <err>' with 1, as the CLI answers a thrown error (ADR 0248, 0282).
func RunPanelCommand(ctx context.Context, opts CommandOptions) int {
	if ctx == nil {
		ctx = context.Background()
	}
	write := opts.Write
	if write == nil {
		write = func(string) {}
	}
	refuse := func(message string) int {
		write("kalfa: " + message + "\n")
		return 1
	}

	if !git.IsRepo(opts.Cwd) {
		return refuse("not a git repository — run the panel from inside the repo you want to watch")
	}
	port, ok := ParsePort(opts.Port)
	if !ok {
		return refuse(`--port must be a whole number from 0 to 65535, not "` + opts.Port + `"`)
	}

	server := NewServer(ServerOptions{
		Cwd:      opts.Cwd,
		Port:     port,
		StateDir: opts.StateDir,
		Version:  opts.Version,
		Token:    opts.Token,
		Clock:    opts.Clock,
		CLI:      opts.CLI,
		Spawner:  opts.Spawner,
		UI:       opts.UI,
		Routes:   opts.Routes,
	})
	if _, err := server.Listen(); err != nil {
		// The route table may have registered cleanups (the job manager).
		_ = server.Close()
		var inUse *PortInUseError
		if errors.As(err, &inUse) {
			return refuse(inUse.Error())
		}
		return refuse(err.Error())
	}

	write("kalfa panel  " + server.URL() + "\n")
	write("Ctrl-C stops the panel. It does not stop a run.\n")
	if opts.OnListening != nil {
		opts.OnListening(server)
	}

	<-ctx.Done()
	_ = server.Close()
	return 0
}
