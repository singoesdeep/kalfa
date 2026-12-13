package cli

import (
	"context"
	"errors"
	"io"
	"path/filepath"

	"github.com/singoesdeep/kalfa/internal/service"
)

// newServiceCmd is `kalfa service` and its subcommands: a per-user job that
// runs `kalfa auto --resume --if-needed` in this repository at logon
// (internal/service, ADR 0321). service itself has no action: bare, it
// prints its help to stderr and exits 1, like queue.
func newServiceCmd(env *Env) *command {
	svc := newCommand(env, "service", "Register a per-user job that resumes a crashed or interrupted run at logon")

	each := []struct {
		name, description string
		do                func(service.System, string, io.Writer) error
	}{
		{"install", "Register the job for this repository and print exactly what was registered", service.Install},
		{"uninstall", "Remove the job install registered for this repository, and nothing else", service.Uninstall},
		{"status", "Show whether the job is registered for this repository and its last result", service.Status},
	}
	for _, e := range each {
		do := e.do
		sub := newCommand(env, e.name, e.description)
		sub.setAction(func(_ context.Context, _ *Invocation) error {
			sys, err := serviceSystem(env)
			if err != nil {
				return fail(env, err.Error())
			}
			repo, err := filepath.Abs(env.Cwd)
			if err != nil {
				return fail(env, err.Error())
			}
			if err := do(sys, repo, env.Stdout); err != nil {
				if errors.Is(err, service.ErrRefused) {
					return &ExitError{Code: 1}
				}
				return fail(env, err.Error())
			}
			return nil
		})
		svc.addCommand(sub)
	}
	return svc
}

// serviceSystem is env.Service when a test set it, else this machine.
func serviceSystem(env *Env) (service.System, error) {
	if env.Service != nil {
		return *env.Service, nil
	}
	return service.Real()
}
