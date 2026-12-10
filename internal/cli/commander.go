package cli

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// This file reproduces the parts of commander 12
// (node_modules/commander/lib/command.js and option.js) that the TypeScript
// program uses: option and argument declarations, parseOptions, _parseCommand,
// the implicit help command, -V/--version, -h/--help and the parse errors.
// cobra holds the tree and runs the actions; it does no routing and no flag
// parsing (ADR 0247).

// option is a commander Option: flags such as "-p, --plan <path>", a
// description and what .default(), .choices(), .argParser() and
// .conflicts() add to it.
type option struct {
	flags       string
	description string
	short       string
	long        string
	required    bool // "<value>": a value must follow
	optional    bool // "[value]": a value may follow
	negate      bool // "--no-x"
	def         *string
	choices     []string
	parse       func(value string) (any, error)
	conflicts   []string
	isVersion   bool
}

// invalidArgument is commander's InvalidArgumentError, thrown by a custom
// argument parser; its message follows "argument '<v>' is invalid.".
type invalidArgument struct{ message string }

func (e *invalidArgument) Error() string { return e.message }

func newOption(flags, description string) *option {
	o := &option{flags: flags, description: description}
	o.required = strings.Contains(flags, "<")
	o.optional = strings.Contains(flags, "[")
	// splitOptionFlags: the very loose /[ |,]+/ split.
	parts := strings.FieldsFunc(flags, func(r rune) bool { return r == ' ' || r == '|' || r == ',' })
	if len(parts) > 1 && !strings.HasPrefix(parts[1], "[") && !strings.HasPrefix(parts[1], "<") {
		o.short, parts = parts[0], parts[1:]
	}
	if len(parts) > 0 {
		o.long = parts[0]
	}
	if o.short == "" && len(o.long) == 2 && o.long[0] == '-' && o.long[1] != '-' {
		o.short, o.long = o.long, ""
	}
	o.negate = strings.HasPrefix(o.long, "--no-")
	return o
}

// withDefault is .default(value) (or the third argument of .option()).
func (o *option) withDefault(value string) *option {
	o.def = &value
	return o
}

// withChoices is .choices(values): a parser that refuses anything else.
func (o *option) withChoices(values ...string) *option {
	o.choices = values
	o.parse = func(v string) (any, error) {
		for _, c := range o.choices {
			if c == v {
				return v, nil
			}
		}
		return nil, &invalidArgument{"Allowed choices are " + strings.Join(o.choices, ", ") + "."}
	}
	return o
}

// withParser is .argParser(fn) (or a function as the third argument of .option()).
func (o *option) withParser(parse func(string) (any, error)) *option {
	o.parse = parse
	return o
}

// withConflicts is .conflicts(names), names being attribute names.
func (o *option) withConflicts(names ...string) *option {
	o.conflicts = names
	return o
}

func (o *option) name() string {
	if o.long != "" {
		return strings.TrimPrefix(o.long, "--")
	}
	return strings.TrimPrefix(o.short, "-")
}

// attributeName is the camel-cased name without "no-": "max-rounds" -> "maxRounds".
func (o *option) attributeName() string {
	words := strings.Split(strings.TrimPrefix(o.name(), "no-"), "-")
	out := words[0]
	for _, w := range words[1:] {
		if w != "" {
			out += strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return out
}

func (o *option) is(arg string) bool {
	return (o.short != "" && o.short == arg) || (o.long != "" && o.long == arg)
}

func (o *option) isBoolean() bool { return !o.required && !o.optional && !o.negate }

// argument is a commander Argument: "<goal>" is required, "[goal]" optional.
type argument struct {
	name        string
	description string
	required    bool
	variadic    bool
}

// humanReadable is humanReadableArgName.
func (a *argument) humanReadable() string {
	name := a.name
	if a.variadic {
		name += "..."
	}
	if a.required {
		return "<" + name + ">"
	}
	return "[" + name + "]"
}

// Action is a command's body. ctx is Run's context; inv holds what was parsed.
type Action func(ctx context.Context, inv *Invocation) error

// Invocation is what commander hands an action: the command's arguments and
// option values. Values are keyed by attribute name ("maxRounds", "interview")
// and are a string for an option with a value, a bool for a flag, or what the
// option's parser returned; an absent key is commander's undefined.
type Invocation struct {
	Args    []string
	values  map[string]any
	sources map[string]string
}

// Value is the option's value and whether it is defined.
func (in *Invocation) Value(attr string) (any, bool) {
	v, ok := in.values[attr]
	return v, ok
}

// String is the option's string value and whether it is defined.
func (in *Invocation) String(attr string) (string, bool) {
	v, ok := in.values[attr].(string)
	return v, ok
}

// Bool is the option's value as a flag; undefined is false.
func (in *Invocation) Bool(attr string) bool {
	v, _ := in.values[attr].(bool)
	return v
}

// Source is "default" or "cli" for a defined option, "" for an undefined one.
func (in *Invocation) Source(attr string) string { return in.sources[attr] }

// command is a commander Command with its cobra counterpart.
type command struct {
	cobra       *cobra.Command
	name        string
	description string
	version     string // set on the root by .version()
	parent      *command
	commands    []*command
	options     []*option
	arguments   []*argument
	action      Action
	env         *Env

	// parse state
	values  map[string]any
	sources map[string]string
	args    []string
}

func newCommand(env *Env, name, description string) *command {
	c := &command{env: env, name: name, description: description}
	c.cobra = &cobra.Command{
		Use:                name,
		Short:              description,
		Args:               cobra.ArbitraryArgs,
		DisableFlagParsing: true,
		SilenceErrors:      true,
		SilenceUsage:       true,
		CompletionOptions:  cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	c.cobra.SetHelpFunc(func(*cobra.Command, []string) {})
	c.cobra.SetUsageFunc(func(*cobra.Command) error { return nil })
	c.cobra.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return err })
	return c
}

// argument declares a positional argument: "<goal>" or "[goal]".
func (c *command) argument(spec, description string) *command {
	a := &argument{description: description, required: strings.HasPrefix(spec, "<")}
	a.name = spec[1 : len(spec)-1]
	if strings.HasSuffix(a.name, "...") {
		a.variadic = true
		a.name = strings.TrimSuffix(a.name, "...")
	}
	c.arguments = append(c.arguments, a)
	c.cobra.Use += " " + spec
	return c
}

// option declares an option and returns it for .withDefault() and the like.
func (c *command) option(flags, description string) *option {
	o := newOption(flags, description)
	c.options = append(c.options, o)
	return o
}

// setVersion is .version(v): the -V, --version option.
func (c *command) setVersion(v string) {
	c.version = v
	c.cobra.Version = v
	o := newOption("-V, --version", "output the version number")
	o.isVersion = true
	c.options = append(c.options, o)
}

// setAction is .action(fn).
func (c *command) setAction(a Action) {
	c.action = a
	c.cobra.RunE = func(cc *cobra.Command, args []string) error {
		return a(cc.Context(), &Invocation{Args: args, values: c.values, sources: c.sources})
	}
}

func (c *command) addCommand(sub *command) {
	sub.parent = c
	c.commands = append(c.commands, sub)
	c.cobra.AddCommand(sub.cobra)
}

// helpOption is the default -h, --help (never registered in options).
var helpOption = newOption("-h, --help", "display help for command")

// hasHelpCommand is _getHelpCommand() != null.
func (c *command) hasHelpCommand() bool {
	return len(c.commands) > 0 && c.action == nil && c.findCommand("help") == nil
}

func (c *command) findCommand(name string) *command {
	if name == "" {
		return nil
	}
	for _, sub := range c.commands {
		if sub.name == name {
			return sub
		}
	}
	return nil
}

func (c *command) findOption(arg string) *option {
	for _, o := range c.options {
		if o.is(arg) {
			return o
		}
	}
	return nil
}

// initValues applies what addOption does at declaration time: defaults, and
// true for a --no-x option without an earlier --x.
func (c *command) initValues() {
	c.values = map[string]any{}
	c.sources = map[string]string{}
	for i, o := range c.options {
		if o.isVersion {
			continue
		}
		attr := o.attributeName()
		if o.negate {
			positive := "--" + strings.TrimPrefix(o.long, "--no-")
			found := false
			for _, earlier := range c.options[:i] {
				if earlier.is(positive) {
					found = true
				}
			}
			if !found {
				if o.def != nil {
					c.values[attr] = *o.def
				} else {
					c.values[attr] = true
				}
				c.sources[attr] = "default"
			}
		} else if o.def != nil {
			c.values[attr] = *o.def
			c.sources[attr] = "default"
		}
	}
}

// exit is commander's _exit through exitOverride: whatever had to be written
// has been, and Run returns the code.
func exit(code int) error { return &ExitError{Code: code} }

// error is commander's .error(): the message on stderr, exit code 1.
func (c *command) error(message string) error {
	writeString(c.env.Stderr, message+"\n")
	return exit(1)
}

// emitOption is the 'option:<name>' listener: version output, or
// handleOptionValue with source 'cli'. value is nil for a flag.
func (c *command) emitOption(o *option, value *string) error {
	if o.isVersion {
		writeString(c.env.Stdout, c.root().version+"\n")
		return exit(0)
	}
	attr := o.attributeName()
	var val any
	if value != nil {
		val = *value
		if o.parse != nil {
			parsed, err := o.parse(*value)
			if err != nil {
				if inv, ok := err.(*invalidArgument); ok {
					return c.error("error: option '" + o.flags + "' argument '" + *value + "' is invalid. " + inv.message)
				}
				return err
			}
			val = parsed
		}
	} else if o.negate {
		val = false
	} else {
		val = true
	}
	c.values[attr] = val
	c.sources[attr] = "cli"
	return nil
}

func maybeOption(arg string) bool { return jsstr.Len(arg) > 1 && arg[0] == '-' }

// parseOptions splits argv into operands and unknown (the first unknown
// option and everything after it), consuming this command's options.
func (c *command) parseOptions(argv []string) (operands, unknown []string, err error) {
	operands, unknown = []string{}, []string{}
	toUnknown := false
	push := func(args ...string) {
		if toUnknown {
			unknown = append(unknown, args...)
		} else {
			operands = append(operands, args...)
		}
	}
	args := append([]string(nil), argv...)
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			if toUnknown {
				push(arg)
			}
			push(args...)
			break
		}
		if maybeOption(arg) {
			if o := c.findOption(arg); o != nil {
				var err error
				switch {
				case o.required:
					if len(args) == 0 {
						return nil, nil, c.error("error: option '" + o.flags + "' argument missing")
					}
					value := args[0]
					args = args[1:]
					err = c.emitOption(o, &value)
				case o.optional:
					var value *string
					if len(args) > 0 && !maybeOption(args[0]) {
						v := args[0]
						args = args[1:]
						value = &v
					}
					err = c.emitOption(o, value)
				default:
					err = c.emitOption(o, nil)
				}
				if err != nil {
					return nil, nil, err
				}
				continue
			}
		}
		if jsstr.Len(arg) > 2 && arg[0] == '-' && arg[1] != '-' {
			if o := c.findOption("-" + jsstr.Slice(arg, 1, 2)); o != nil {
				rest := jsstr.SliceFrom(arg, 2)
				// _combineFlagAndOptionalValue is true by default.
				if o.required || o.optional {
					if err := c.emitOption(o, &rest); err != nil {
						return nil, nil, err
					}
				} else {
					if err := c.emitOption(o, nil); err != nil {
						return nil, nil, err
					}
					args = append([]string{"-" + rest}, args...)
				}
				continue
			}
		}
		if strings.HasPrefix(arg, "--") {
			if index := strings.Index(arg, "="); index > 2 {
				if o := c.findOption(arg[:index]); o != nil && (o.required || o.optional) {
					value := arg[index+1:]
					if err := c.emitOption(o, &value); err != nil {
						return nil, nil, err
					}
					continue
				}
			}
		}
		if maybeOption(arg) {
			toUnknown = true
		}
		push(arg)
	}
	return operands, unknown, nil
}

func (c *command) root() *command {
	r := c
	for r.parent != nil {
		r = r.parent
	}
	return r
}

// ancestry is _getCommandAndAncestors(): this command, then its parents.
func (c *command) ancestry() []*command {
	var out []*command
	for cmd := c; cmd != nil; cmd = cmd.parent {
		out = append(out, cmd)
	}
	return out
}

// parseCommand is _parseCommand(operands, unknown).
func (c *command) parseCommand(ctx context.Context, operands, unknown []string) error {
	c.initValues()
	parsedOperands, parsedUnknown, err := c.parseOptions(unknown)
	if err != nil {
		return err
	}
	operands = append(append([]string{}, operands...), parsedOperands...)
	unknown = parsedUnknown
	c.args = append(append([]string{}, operands...), unknown...)

	if len(operands) > 0 && c.findCommand(operands[0]) != nil {
		return c.dispatchSubcommand(ctx, operands[0], operands[1:], unknown)
	}
	if c.hasHelpCommand() && len(operands) > 0 && operands[0] == "help" {
		name := ""
		if len(operands) > 1 {
			name = operands[1]
		}
		return c.dispatchHelpCommand(ctx, name)
	}
	if len(c.commands) > 0 && len(c.args) == 0 && c.action == nil {
		return c.help(true)
	}
	if err := c.outputHelpIfRequested(parsedUnknown); err != nil {
		return err
	}
	for _, cmd := range c.ancestry() {
		if err := cmd.checkConflicts(); err != nil {
			return err
		}
	}
	checkUnknown := func() error {
		if len(parsedUnknown) > 0 {
			return c.unknownOption(parsedUnknown[0])
		}
		return nil
	}
	switch {
	case c.action != nil:
		if err := checkUnknown(); err != nil {
			return err
		}
		if err := c.processArguments(); err != nil {
			return err
		}
		c.cobra.SetContext(ctx)
		return c.cobra.RunE(c.cobra, c.args)
	case len(operands) > 0:
		if len(c.commands) > 0 {
			return c.unknownCommand()
		}
		if err := checkUnknown(); err != nil {
			return err
		}
		return c.processArguments()
	case len(c.commands) > 0:
		if err := checkUnknown(); err != nil {
			return err
		}
		return c.help(true)
	default:
		if err := checkUnknown(); err != nil {
			return err
		}
		return c.processArguments()
	}
}

func (c *command) dispatchSubcommand(ctx context.Context, name string, operands, unknown []string) error {
	sub := c.findCommand(name)
	if sub == nil {
		return c.help(true)
	}
	return sub.parseCommand(ctx, operands, unknown)
}

// dispatchHelpCommand is `help [command]`.
func (c *command) dispatchHelpCommand(ctx context.Context, name string) error {
	if name == "" {
		return c.help(false)
	}
	if sub := c.findCommand(name); sub != nil {
		return sub.help(false)
	}
	return c.dispatchSubcommand(ctx, name, nil, []string{"--help"})
}

// help is .help(): the help on stdout and exit 0, or with error on stderr and exit 1.
func (c *command) help(isError bool) error {
	if isError {
		writeString(c.env.Stderr, c.helpInformation())
		return exit(1)
	}
	writeString(c.env.Stdout, c.helpInformation())
	return exit(0)
}

func (c *command) outputHelpIfRequested(args []string) error {
	for _, arg := range args {
		if helpOption.is(arg) {
			return c.help(false)
		}
	}
	return nil
}

// processArguments checks that every required argument was given; commander
// 12 allows excess arguments by default.
func (c *command) processArguments() error {
	for i, a := range c.arguments {
		if a.required && i >= len(c.args) {
			return c.error("error: missing required argument '" + a.name + "'")
		}
	}
	return nil
}

// checkConflicts is _checkForConflictingLocalOptions.
func (c *command) checkConflicts() error {
	var defined []*option
	for _, o := range c.options {
		attr := o.attributeName()
		if _, ok := c.values[attr]; ok && c.sources[attr] != "default" {
			defined = append(defined, o)
		}
	}
	for _, o := range defined {
		if len(o.conflicts) == 0 {
			continue
		}
		for _, other := range defined {
			if contains(o.conflicts, other.attributeName()) {
				return c.error("error: option '" + c.bestOption(o).flags + "' cannot be used with option '" + c.bestOption(other).flags + "'")
			}
		}
	}
	return nil
}

// bestOption is findBestOptionFromValue in _conflictingOption: the --no-x
// option when the value is false, else the positive one.
func (c *command) bestOption(o *option) *option {
	attr := o.attributeName()
	var negative, positive *option
	for _, t := range c.options {
		if t.attributeName() != attr {
			continue
		}
		if t.negate && negative == nil {
			negative = t
		}
		if !t.negate && positive == nil {
			positive = t
		}
	}
	// No option here has a preset, so only the false value picks --no-x.
	if negative != nil && c.values[attr] == false {
		return negative
	}
	if positive != nil {
		return positive
	}
	return o
}

func (c *command) unknownOption(flag string) error {
	suggestion := ""
	if strings.HasPrefix(flag, "--") {
		var candidates []string
		for cmd := c; cmd != nil; cmd = cmd.parent {
			for _, o := range cmd.visibleOptions() {
				if o.long != "" {
					candidates = append(candidates, o.long)
				}
			}
		}
		suggestion = suggestSimilar(flag, candidates)
	}
	return c.error("error: unknown option '" + flag + "'" + suggestion)
}

func (c *command) unknownCommand() error {
	name := c.args[0]
	var candidates []string
	for _, sub := range c.visibleCommands() {
		candidates = append(candidates, sub.name)
	}
	return c.error("error: unknown command '" + name + "'" + suggestSimilar(name, candidates))
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
