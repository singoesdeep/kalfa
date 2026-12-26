// Package cli is the Go port of src/cli: the kalfa command tree on cobra,
// with commander 12's parsing, help and errors reproduced byte for byte.
package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/singoesdeep/kalfa/internal/browser"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/service"
)

// Env is everything a command touches outside its arguments.
type Env struct {
	Cwd         string
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	StdoutIsTTY bool
	// NotifySignals relays interrupts to c until stop is called. nil means
	// signal.Notify(c, os.Interrupt, syscall.SIGTERM), stopped by signal.Stop.
	NotifySignals func(c chan<- os.Signal) (stop func())
	// Service is the machine `kalfa service` registers its job on. nil means
	// service.Real(): this machine and the running executable.
	Service *service.System
	// CapabilityProbe asks the CLIs what the agents can do, for a plan with
	// non-build tasks and for planning with a screenshot gate. nil means capability.ProbeCLI.
	CapabilityProbe capability.Probe
	// FindBrowser finds the browser `kalfa snap` takes its picture with and
	// `kalfa doctor` reports. nil means browser.Finder{}.Find: KALFA_BROWSER,
	// or one on this machine.
	FindBrowser func() (browser.Browser, error)
}

func defaultNotifySignals(c chan<- os.Signal) func() {
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	return func() { signal.Stop(c) }
}

// Run builds a fresh command tree, parses args (without the program name) as
// commander would, runs the chosen action and returns the exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if env.NotifySignals == nil {
		env.NotifySignals = defaultNotifySignals
	}
	program := newProgram(&env)
	return exitCode(&env, program.parseCommand(ctx, nil, args))
}

// exitCode maps an action's result to the exit code: nil is 0, *ExitError
// its Code, and any other error is written as 'kalfa: <err>' with 1 (ADR 0248).
func exitCode(env *Env, err error) int {
	if err == nil {
		return 0
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	writeString(env.Stderr, "kalfa: "+err.Error()+"\n")
	return 1
}

// newProgram is buildProgram(): the root command and every subcommand, in
// the TypeScript program's registration order.
func newProgram(env *Env) *command {
	program := newCommand(env, "kalfa", "Unattended, gate-driven build runner. One agent writes, another reviews.")
	program.setVersion(Version)
	for _, sub := range []*command{
		newInitCmd(env),
		newAuditCmd(env),
		newValidateCmd(env),
		newContractCmd(env),
		newDoctorCmd(env),
		newSnapCmd(env),
		newStatusCmd(env),
		newFollowupCmd(env),
		newStopCmd(env),
		newSpecCmd(env),
		newPlanCmd(env),
		newRunCmd(env),
		newAutoCmd(env),
		newQueueCmd(env),
		newGcCmd(env),
		newPanelCmd(env),
		newServiceCmd(env),
	} {
		program.addCommand(sub)
	}
	return program
}
