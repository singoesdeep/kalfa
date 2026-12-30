package agents

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// needsCmdQuoting is /[\s"^&|<>()%!]/ with JavaScript's \s.
func needsCmdQuoting(arg string) bool {
	for _, r := range arg {
		if jsstr.IsSpace(r) || strings.ContainsRune(`"^&|<>()%!`, r) {
			return true
		}
	}
	return false
}

// QuoteForCmd quotes one argument for cmd.exe (quoteForCmd in
// src/agents/provider.ts).
//
// Narrow by design: the arguments here are flags, model ids and paths that
// Kalfa itself constructs, plus the inline JSON schema. An argument without
// a quote is wrapped in double quotes. One with a quote is escaped for the
// program's MSVCRT argv parser (`\"` for a quote, the backslash run before a
// quote doubled, a trailing backslash run doubled), and then every
// metacharacter cmd.exe would see outside its own idea of the quote state
// is caret-escaped. `%VAR%` and `.cmd` shims are not covered, as in the
// TypeScript.
func QuoteForCmd(arg string) string {
	if !needsCmdQuoting(arg) {
		return arg
	}
	if !strings.Contains(arg, `"`) {
		return `"` + arg + `"`
	}

	// `"${arg.replace(/(\\*)"/g, '$1$1\\"').replace(/(\\+)$/, '$1$1')}"`
	var escaped strings.Builder
	escaped.WriteByte('"')
	run := 0
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		switch c {
		case '\\':
			run++
			continue
		case '"':
			escaped.WriteString(strings.Repeat(`\`, 2*run))
			escaped.WriteString(`\"`)
		default:
			escaped.WriteString(strings.Repeat(`\`, run))
			escaped.WriteByte(c)
		}
		run = 0
	}
	escaped.WriteString(strings.Repeat(`\`, 2*run))
	escaped.WriteByte('"')

	// Every byte of a multi-byte UTF-8 sequence is >= 0x80, so walking
	// bytes sees exactly the ASCII characters a code-point walk would.
	s := escaped.String()
	var out strings.Builder
	inQuotes := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' {
			inQuotes = !inQuotes
		} else if !inQuotes && strings.IndexByte("&|<>^()%!", c) >= 0 {
			out.WriteByte('^')
		}
		out.WriteByte(c)
	}
	return out.String()
}

// FormatBudget is a budget as claude's `--max-budget-usd` should see it:
// rounded down to a hundredth of a cent, never up, and floored at 0.0001 so
// a nearly-spent budget is still a valid number.
func FormatBudget(usd float64) string {
	return validation.FormatNumber(math.Max(0.0001, math.Floor(usd*10000)/10000))
}

// DenyPermissions is the `permissions` member of the deny settings document.
type DenyPermissions struct {
	Deny []string `json:"deny"`
}

// DenySettingsDocument is the Claude Code settings document that carries
// the deny rules: {"permissions":{"deny":[...]}}.
type DenySettingsDocument struct {
	Permissions DenyPermissions `json:"permissions"`
}

// DenySettings is denySettings: the settings document for denyCommands. The
// rules are copied, and a nil list marshals as [] rather than null.
func DenySettings(denyCommands []string) DenySettingsDocument {
	deny := make([]string, len(denyCommands))
	copy(deny, denyCommands)
	return DenySettingsDocument{Permissions: DenyPermissions{Deny: deny}}
}

// ClaudeArgExtras ports ClaudeArgExtras. Empty strings and nil are absent.
type ClaudeArgExtras struct {
	// A file holding the text for --append-system-prompt-file.
	SystemPromptFile string
	// Forces the final answer to this JSON schema; passed inline, minified.
	// A json.RawMessage is compacted as is; any other value is marshalled.
	JSONSchema any
	// A settings file: Kalfa uses it for permissions.deny.
	SettingsFile string
	// Hard spend limit for this one invocation.
	MaxBudgetUsd *float64
	// More directories the agent may read, after the agent's own add_dirs.
	AddDirs []string
}

// stringifyJSON is JSON.stringify for --json-schema: minified, no HTML
// escaping, U+2028 and U+2029 raw. A value that cannot be encoded panics, as
// JSON.stringify throws (ADR 0174, amended by ADR 0286).
func stringifyJSON(v any) string {
	text, err := jsstr.Marshal(v)
	if err != nil {
		panic("agents: cannot encode --json-schema: " + err.Error())
	}
	return text
}

// ClaudeArgs is claudeArgs: the argv for `claude -p`, flags in the order the
// TypeScript emits them. stream-json needs --verbose under -p.
func ClaudeArgs(agent config.Agent, extras ClaudeArgExtras) []string {
	args := []string{
		"-p",
		"--output-format",
		"stream-json",
		"--verbose",
		"--permission-mode",
		agent.PermissionMode,
	}
	// `if (agent.model)`: an empty model is falsy and omitted.
	if agent.Model != nil && *agent.Model != "" {
		args = append(args, "--model", *agent.Model)
	}
	if agent.MaxTurns != nil {
		args = append(args, "--max-turns", strconv.Itoa(*agent.MaxTurns))
	}
	// A file, never the text itself: cmd.exe ends the command line at the
	// first line break.
	if extras.SystemPromptFile != "" {
		args = append(args, "--append-system-prompt-file", extras.SystemPromptFile)
	}
	// Inline, because --json-schema takes JSON and not a path. Minified, so
	// it holds no line breaks, and no whitespace outside its strings.
	if extras.JSONSchema != nil {
		args = append(args, "--json-schema", stringifyJSON(extras.JSONSchema))
	}
	if extras.SettingsFile != "" {
		args = append(args, "--settings", extras.SettingsFile)
	}
	if extras.MaxBudgetUsd != nil {
		args = append(args, "--max-budget-usd", FormatBudget(*extras.MaxBudgetUsd))
	}
	if len(agent.Tools) > 0 {
		args = append(args, "--tools", strings.Join(agent.Tools, ","))
	}
	if agent.StrictMCPConfig != nil && *agent.StrictMCPConfig {
		args = append(args, "--strict-mcp-config")
	}
	if len(agent.AllowedTools) > 0 {
		args = append(args, "--allowed-tools")
		args = append(args, agent.AllowedTools...)
	}
	if len(agent.DisallowedTools) > 0 {
		args = append(args, "--disallowed-tools")
		args = append(args, agent.DisallowedTools...)
	}
	for _, dir := range agent.AddDirs {
		args = append(args, "--add-dir", dir)
	}
	for _, dir := range extras.AddDirs {
		args = append(args, "--add-dir", dir)
	}
	if agent.PermissionMode == "bypassPermissions" {
		args = append(args, "--dangerously-skip-permissions")
	}
	return args
}

// CodexArgs is codexArgs: the argv for `codex exec`. `-` reads the prompt
// from stdin; `--json` makes stdout JSONL events, which carry token usage.
// An empty schemaPath is absent.
func CodexArgs(agent config.Agent, schemaPath string) []string {
	args := []string{"exec", "-", "--json", "--sandbox", agent.Sandbox, "--skip-git-repo-check"}
	if agent.Model != nil && *agent.Model != "" {
		args = append(args, "--model", *agent.Model)
	}
	if schemaPath != "" {
		args = append(args, "--output-schema", schemaPath)
	}
	for _, dir := range agent.AddDirs {
		args = append(args, "--add-dir", dir)
	}
	return args
}

// codexImageFlag attaches one image to the prompt of `codex exec`.
const codexImageFlag = "--image"

// codexImageArgs names each image with a flag of its own. The flag takes any
// number of values, so it must come after the `-` CodexArgs starts with and
// be followed by another flag, or codex would read `-` as an image. Only the
// first prompts.MaxAttachedImages are attached; the prompt has to name the
// rest by path.
func codexImageArgs(images []string) []string {
	var args []string
	for _, image := range images[:min(len(images), prompts.MaxAttachedImages)] {
		args = append(args, codexImageFlag, image)
	}
	return args
}

// codexSearchArgs is the argv of `codex exec` with web search turned on by the
// flag at its place. A flag before `exec` has not been seen to reach it, so the
// config key that means the same goes along; codex ignores a key it does not
// know.
func codexSearchArgs(args []string, place types.CodexSearch) []string {
	switch place {
	case types.CodexSearchExec:
		return append(args, "--search")
	case types.CodexSearchTopLevel:
		return append(append([]string{"--search"}, args...), "-c", "web_search=live")
	}
	return args
}

// claudeReadDirs are the directories claude needs --add-dir for: those that
// hold an image outside cwd, then readDirs, each once.
func claudeReadDirs(cwd string, images, readDirs []string) []string {
	var dirs []string
	add := func(dir string) {
		// Cleaned: a trailing backslash would escape the quote cmd.exe needs
		// around a path with a space.
		if dir = filepath.Clean(dir); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, image := range images {
		if dir := filepath.Dir(image); !insideDir(cwd, dir) {
			add(dir)
		}
	}
	for _, dir := range readDirs {
		add(dir)
	}
	return dirs
}

// insideDir is whether dir is root or below it, by their paths alone. An empty
// root is the current directory.
func insideDir(root, dir string) bool {
	abs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(abs, dir)
	return err == nil && filepath.IsLocal(rel)
}
