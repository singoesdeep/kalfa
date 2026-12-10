package cli

import (
	"context"
	"io"
	"strings"
)

// OptionInfo describes one option of a command as commander declares it.
type OptionInfo struct {
	// Flags is the whole declaration, e.g. "-p, --plan <path>".
	Flags string
	// Long is the long flag, e.g. "--plan"; "" when the option has none.
	Long        string
	Description string
	// TakesValue is commander's required || optional: a value follows the flag.
	TakesValue bool
	// Negate is true for a --no-x option.
	Negate bool
	// Default is the declared default; nil when there is none.
	Default *string
}

// ArgumentInfo describes one positional argument of a command.
type ArgumentInfo struct {
	Name     string
	Required bool
}

// CommandInfo is one runnable command of the program: its words (["queue",
// "add"] for a subcommand), its options in declaration order and its
// positional arguments.
type CommandInfo struct {
	Path      []string
	Options   []OptionInfo
	Arguments []ArgumentInfo
}

// CommandTree lists every runnable command of a freshly built program, in
// registration order. A command group (`queue`) is walked into its
// subcommands and never listed itself; the root's own options (--version)
// are not included. The panel's catalog test checks itself against it
// (ADR 0277).
func CommandTree() []CommandInfo {
	program := newProgram(&Env{Stdout: io.Discard, Stderr: io.Discard})
	var out []CommandInfo
	var walk func(c *command, prefix []string)
	walk = func(c *command, prefix []string) {
		if len(c.commands) > 0 {
			for _, sub := range c.commands {
				walk(sub, append(append([]string{}, prefix...), sub.name))
			}
			return
		}
		info := CommandInfo{Path: prefix, Options: []OptionInfo{}, Arguments: []ArgumentInfo{}}
		for _, o := range c.options {
			opt := OptionInfo{
				Flags:       o.flags,
				Long:        o.long,
				Description: o.description,
				TakesValue:  o.required || o.optional,
				Negate:      o.negate,
			}
			if o.def != nil {
				def := *o.def
				opt.Default = &def
			}
			info.Options = append(info.Options, opt)
		}
		for _, a := range c.arguments {
			info.Arguments = append(info.Arguments, ArgumentInfo{Name: a.name, Required: a.required})
		}
		out = append(out, info)
	}
	for _, sub := range program.commands {
		walk(sub, []string{sub.name})
	}
	return out
}

// ParsedCall is what a stubbed action was called with: the command's name,
// its arguments and its option values keyed by attribute name ("dryRun",
// "interview"), as Invocation holds them.
type ParsedCall struct {
	Name   string
	Args   []string
	Values map[string]any
}

// ParseResult is the outcome of ParseOnly.
type ParseResult struct {
	// Calls holds one entry per action that ran: one for a parse that reached
	// an action, none for one that stopped with an error or help.
	Calls []ParsedCall
	// Code is the exit code Run would return.
	Code int
	// Stderr is what the parse wrote to stderr (commander's error messages).
	Stderr string
}

// ParseOnly parses args (without the program name) with a freshly built
// program whose every action, subcommands and groups included, is replaced
// by a recorder, so nothing runs. It is commander's parseAsync(argv,
// {from: 'user'}) under exitOverride with every action stubbed, which the
// panel's catalog test uses to prove its argv is what the CLI accepts
// (ADR 0277).
func ParseOnly(args []string) ParseResult {
	var stderr strings.Builder
	env := &Env{Stdout: io.Discard, Stderr: &stderr}
	program := newProgram(env)
	var calls []ParsedCall
	var stub func(c *command)
	stub = func(c *command) {
		cmd := c
		cmd.setAction(func(_ context.Context, inv *Invocation) error {
			values := map[string]any{}
			for k, v := range inv.values {
				values[k] = v
			}
			calls = append(calls, ParsedCall{Name: cmd.name, Args: append([]string{}, inv.Args...), Values: values})
			return nil
		})
		for _, sub := range c.commands {
			stub(sub)
		}
	}
	for _, sub := range program.commands {
		stub(sub)
	}
	code := exitCode(env, program.parseCommand(context.Background(), nil, args))
	return ParseResult{Calls: calls, Code: code, Stderr: stderr.String()}
}
