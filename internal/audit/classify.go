package audit

import (
	"regexp"
	"slices"
	"strings"
)

// writeFlags make a check change files or never end. A command with one of
// them is not a check, whatever its program is.
var writeFlags = []string{
	"--fix", "--write", "-w", "--watch", "-u", "--update", "--updateSnapshot", "--update-snapshots",
}

// deniedWords are the words of a script name that say it does more than
// check.
var deniedWords = []string{
	"fix", "write", "watch", "deploy", "publish", "release", "dev", "start",
	"serve", "install", "update", "docker",
}

// scriptWords give a script's kind, the first match winning.
var scriptWords = []struct {
	kind  Kind
	words []string
}{
	{KindE2E, []string{"e2e"}},
	{KindTypecheck, []string{"typecheck", "types"}},
	{KindLint, []string{"lint"}},
	{KindFormat, []string{"format", "fmt"}},
	{KindTest, []string{"test"}},
	{KindBuild, []string{"build"}},
}

// classify says what kind of check command is, and false for a command that
// is not recognised as one. The audit runs what is recognised on the user's
// machine, so this is an allowlist: whole tokens in known positions, and a
// refusal for everything else.
//
// command is one simple command, without shell syntax. stepName is the name
// its CI step has, if any.
func classify(command, stepName string) (Kind, bool) {
	tokens := tokenize(command)
	if len(tokens) == 0 || slices.ContainsFunc(tokens, isWriteFlag) {
		return "", false
	}
	first, rest := tokens[0], tokens[1:]
	second := ""
	if len(rest) > 0 {
		second = rest[0]
	}
	switch first {
	case "go":
		return classifyGo(rest, stepName)
	case "npm", "pnpm", "yarn", "bun":
		return classifyNode(first, rest)
	case "npx", "bunx":
		return nodeTool(rest)
	case "cargo":
		switch second {
		case "build", "check":
			return KindBuild, true
		case "clippy":
			return KindLint, true
		case "test":
			return KindTest, true
		case "fmt":
			return KindFormat, slices.Contains(rest, "--check")
		}
	case "uv", "poetry":
		if second == "run" {
			return pythonTool(rest[1:])
		}
	case "make", "just":
		// Anything beside the target may be a second target, or another
		// makefile.
		if len(rest) == 1 {
			return classifyScript(second)
		}
	case "mvn":
		return classifyGoals(rest, mavenGoals, mavenValueFlags)
	case "gradle", "gradlew", "./gradlew":
		return classifyGoals(rest, gradleTasks, gradleValueFlags)
	case "dotnet":
		switch second {
		case "build":
			return KindBuild, true
		case "test":
			return KindTest, true
		}
	case "bundle":
		if second == "exec" && len(rest) > 1 {
			switch rest[1] {
			case "rspec":
				return KindTest, true
			case "rubocop":
				return KindLint, true
			}
		}
	case "composer":
		return KindTest, second == "test"
	case "golangci-lint":
		return KindLint, second == "run"
	case "staticcheck":
		return KindLint, true
	case "phpunit", "vendor/bin/phpunit", "./vendor/bin/phpunit":
		return KindTest, true
	}
	if kind, ok := nodeTool(tokens); ok {
		return kind, true
	}
	return pythonTool(tokens)
}

// isWriteFlag also catches a flag given as --watch=true. --watch=false asks
// for the opposite.
func isWriteFlag(token string) bool {
	name, value, _ := strings.Cut(token, "=")
	return slices.Contains(writeFlags, name) && value != "false"
}

func classifyGo(args []string, stepName string) (Kind, bool) {
	if len(args) == 0 {
		return "", false
	}
	switch args[0] {
	case "build":
		return KindBuild, true
	case "vet":
		return KindLint, true
	case "test":
		return KindTest, true
	case "run":
		if len(args) < 2 || !strings.HasPrefix(args[1], "./") {
			return "", false
		}
		// A step called "Publish the test report" is no check.
		words := append(splitWords(args[1]), splitWords(stepName)...)
		switch {
		case hasAny(words, deniedWords...):
			return "", false
		case hasAny(words, "fmt", "gofmt", "format"):
			return KindFormat, true
		case hasAny(words, "lint", "vet", "check"):
			return KindLint, true
		case hasAny(words, "test"):
			return KindTest, true
		}
	}
	return "", false
}

// classifyNode is for the package managers.
func classifyNode(manager string, args []string) (Kind, bool) {
	if len(args) == 0 {
		return "", false
	}
	switch {
	case args[0] == "run":
		if len(args) < 2 {
			return "", false
		}
		return classifyScript(args[1])
	case args[0] == "test":
		return KindTest, true
	case manager == "pnpm" && args[0] == "exec":
		return nodeTool(args[1:])
	case manager == "yarn":
		if kind, ok := nodeTool(args); ok {
			return kind, true
		}
		return classifyScript(args[0])
	case manager == "pnpm":
		return classifyScript(args[0])
	}
	return "", false
}

// classifyScript goes by the name of a package.json script, a make target or
// a just recipe.
func classifyScript(name string) (Kind, bool) {
	// `bun run scripts/x.test.ts` runs a file, and a flag is no name.
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return strings.ContainsRune(":-_.", r)
	})
	if hasAny(words, deniedWords...) {
		return "", false
	}
	for _, s := range scriptWords {
		if hasAny(words, s.words...) {
			// A script that only formats usually rewrites the files.
			return s.kind, s.kind != KindFormat || slices.Contains(words, "check")
		}
	}
	return "", false
}

// nodeTool is for the JavaScript tools that check, called by their own name.
func nodeTool(tokens []string) (Kind, bool) {
	if len(tokens) == 0 {
		return "", false
	}
	args := tokens[1:]
	second := ""
	if len(args) > 0 {
		second = args[0]
	}
	switch tokens[0] {
	case "eslint":
		return KindLint, true
	case "biome":
		return KindLint, second == "check" || second == "ci"
	case "prettier":
		return KindFormat, hasAny(args, "--check", "-c")
	case "tsc":
		return KindTypecheck, true
	case "vitest":
		return KindTest, second == "run"
	case "jest":
		return KindTest, true
	case "playwright":
		return KindE2E, second == "test"
	case "cypress":
		return KindE2E, second == "run"
	}
	return "", false
}

// pythonTool is for the Python tools that check, called by their own name.
func pythonTool(tokens []string) (Kind, bool) {
	if len(tokens) == 0 {
		return "", false
	}
	args := tokens[1:]
	switch tokens[0] {
	case "pytest":
		return KindTest, true
	case "python", "python3":
		return KindTest, len(args) > 1 && args[0] == "-m" && args[1] == "pytest"
	case "ruff":
		if len(args) > 0 && args[0] == "format" {
			return KindFormat, slices.Contains(args, "--check")
		}
		return KindLint, len(args) > 0 && args[0] == "check"
	case "flake8":
		return KindLint, true
	case "black":
		return KindFormat, slices.Contains(args, "--check")
	case "mypy", "pyright":
		return KindTypecheck, true
	}
	return "", false
}

// The goals and tasks a Maven or Gradle command may name. One with an empty
// kind may stand beside a check but is none itself.
var (
	mavenGoals = map[string]Kind{
		"clean": "", "test": KindTest, "verify": KindTest, "package": KindBuild, "compile": KindBuild,
	}
	gradleTasks = map[string]Kind{
		"clean": "", "test": KindTest, "check": KindTest, "build": KindBuild,
	}
	mavenValueFlags  = []string{"-f", "--file", "-pl", "--projects"}
	gradleValueFlags = []string{"-x", "--exclude-task", "-p", "--project-dir", "--tests"}
)

// classifyGoals accepts a command only when it knows every goal in it:
// `mvn verify deploy` and `gradle build publish` do more than check.
// valueFlags are the flags whose value is the next token.
func classifyGoals(args []string, goals map[string]Kind, valueFlags []string) (Kind, bool) {
	var kind Kind
	for i := 0; i < len(args); i++ {
		if slices.Contains(valueFlags, args[i]) {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		k, known := goals[args[i]]
		if !known {
			return "", false
		}
		if k != "" && kind != KindTest {
			kind = k
		}
	}
	return kind, kind != ""
}

var notWord = regexp.MustCompile(`[^a-z0-9]+`)

func splitWords(s string) []string {
	return notWord.Split(strings.ToLower(s), -1)
}

func hasAny(list []string, wanted ...string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return slices.Contains(wanted, s) })
}

// tokenize splits a simple command at the spaces outside its quotes, and
// drops the quotes.
func tokenize(command string) []string {
	var tokens []string
	var token strings.Builder
	var quote rune
	started := false
	for _, r := range command {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			quote, started = r, true
		case quote == 0 && (r == ' ' || r == '\t'):
			if started {
				tokens = append(tokens, token.String())
			}
			token.Reset()
			started = false
		default:
			token.WriteRune(r)
			started = true
		}
	}
	if started {
		tokens = append(tokens, token.String())
	}
	return tokens
}
