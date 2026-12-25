package config

import (
	"regexp"
	"slices"
	"strings"
)

// CommandPlaceholders are the placeholders a command agent's template may
// use; CommandRequiredPlaceholders those it must.
var (
	CommandPlaceholders         = []string{"prompt_file", "output_dir", "width", "height"}
	CommandRequiredPlaceholders = []string{"prompt_file", "output_dir"}
)

// commandPlaceholder matches {name}, and ${name} so that a shell variable
// can be told apart and left alone.
var commandPlaceholder = regexp.MustCompile(`\$?\{[A-Za-z][A-Za-z0-9_-]*\}`)

// ExpandCommand replaces every {name} in a command template with what value
// returns for it, in one pass: a value that itself holds a placeholder is not
// expanded again. ${name} is the shell's and stays as written, as do braces
// around anything but a name.
func ExpandCommand(template string, value func(name string) string) string {
	return commandPlaceholder.ReplaceAllStringFunc(template, func(match string) string {
		if match[0] == '$' {
			return match
		}
		return value(match[1 : len(match)-1])
	})
}

// commandProblems is what is wrong with a command template, in words.
func commandProblems(template string) []string {
	if strings.TrimSpace(template) == "" {
		return []string{"command must not be empty"}
	}
	var problems []string
	// cmd.exe ends the command at a line break, silently.
	if strings.ContainsAny(template, "\r\n") {
		problems = append(problems, "command must be a single line")
	}
	seen := map[string]bool{}
	ExpandCommand(template, func(name string) string {
		if !seen[name] && !slices.Contains(CommandPlaceholders, name) {
			problems = append(problems, "command has an unknown placeholder {"+name+"}; "+
				"it may use {"+strings.Join(CommandPlaceholders, "}, {")+"}")
		}
		seen[name] = true
		return ""
	})
	for _, name := range CommandRequiredPlaceholders {
		if !seen[name] {
			problems = append(problems, "command must use {"+name+"}")
		}
	}
	return problems
}
