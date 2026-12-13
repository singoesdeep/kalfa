package agents

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/types"
)

// The JavaScript regexes of src/agents/provider-failure.ts are rewritten for
// RE2 as ADR 0171 lists: the i flag is (?i), JavaScript's \s is jsSpace and
// its dot is jsDot. \b, \d and \w are ASCII in both and kept.
const (
	// JavaScript's \s: WhiteSpace and LineTerminator.
	jsSpace = `[\t-\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`
	// JavaScript's . without the s flag: anything but a line terminator.
	jsDot = `[^\n\r\x{2028}\x{2029}]`
)

// FailurePattern is one entry of PROVIDER_FAILURE_PATTERNS.
type FailurePattern struct {
	ID string
	// Kind is types.ProviderFatal or types.ProviderTransient.
	Kind    string
	Pattern *regexp.Regexp
}

var missingCli = FailurePattern{
	ID:   "missing-cli",
	Kind: types.ProviderFatal,
	Pattern: regexp.MustCompile(`(?i)\bspawn (?:claude|codex) ENOENT\b|(?:^|` + jsSpace + `|['"])(?:claude|codex)(?:\.cmd)?['"]?:?` +
		jsSpace + `*(?:is not recognized|command not found|not found)\b`),
}

// ProviderFailurePatterns ports PROVIDER_FAILURE_PATTERNS, in the same order:
// the first pattern that matches decides the kind.
var ProviderFailurePatterns = []FailurePattern{
	{ID: "authentication", Kind: types.ProviderFatal, Pattern: regexp.MustCompile(`(?i)failed to authenticate|auth(?:entication)?[ _-](?:failed|error|required)|oauth (?:session|token)` +
		jsDot + `*(?:expired|invalid)|invalid[ _-](?:credentials|(?:x-)?api[ _-]?key|grant)|(?:api[ _-]?key|access token|refresh token)` +
		jsDot + `*(?:invalid|expired|could not be refreshed|already used)|not logged in|please (?:run /login|log in)|\bunauthorized\b`)},
	missingCli,
	{ID: "usage-limit", Kind: types.ProviderTransient, Pattern: regexp.MustCompile(`(?i)(?:usage|session|weekly|daily)[ _-]limit|you(?:'ve| have) hit your limit|(?:insufficient_quota|quota exceeded|exceeded your current quota)`)},
	{ID: "rate-limit", Kind: types.ProviderTransient, Pattern: regexp.MustCompile(`(?i)rate[ _-]?limit(?:ed|ing|s|_error)?|too many requests`)},
	{ID: "overload", Kind: types.ProviderTransient, Pattern: regexp.MustCompile(`(?i)\boverloaded(?:_error)?\b|server (?:is )?at capacity`)},
	{ID: "api-status", Kind: types.ProviderTransient, Pattern: regexp.MustCompile(`(?i)(?:\b(?:API Error|HTTP(?:/\d(?:\.\d)?)?(?: error)?|(?:unexpected )?status(?: code)?|server error)` +
		jsSpace + `*[:=]?` + jsSpace + `*(?:429|5\d{2})\b)|(?:^` + jsSpace + `*(?:429|5\d{2})` + jsSpace +
		`+(?:Too Many Requests|Internal Server Error|Bad Gateway|Service Unavailable|Gateway Timeout)\b)`)},
	{ID: "network", Kind: types.ProviderTransient, Pattern: regexp.MustCompile(`(?i)\b(?:ECONNRESET|ECONNREFUSED|ECONNABORTED|ETIMEDOUT|ENOTFOUND|EAI_AGAIN|ERR_NETWORK|UND_ERR_CONNECT_TIMEOUT)\b|network[ _-](?:error|failure|connection lost)|connection (?:error|reset|refused|timed out|closed)|stream disconnected|(?:error sending|failed to send) request|unable to connect to (?:API|Anthropic|OpenAI)`)},
}

// multilinePatterns holds `new RegExp(pattern.source, pattern.flags + 'm')`
// for each entry of ProviderFailurePatterns, in the same order.
var multilinePatterns = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(ProviderFailurePatterns))
	for i, p := range ProviderFailurePatterns {
		out[i] = regexp.MustCompile(`(?m)` + p.Pattern.String())
	}
	return out
}()

// ProviderUnavailablePrefix starts the stop reason of a run a provider
// failure paused.
const ProviderUnavailablePrefix = "provider unavailable: "

// MissingProviderCli reports a fatal failure when message says the claude or
// codex CLI is not installed, and nil otherwise.
func MissingProviderCli(message string) *types.ProviderFailure {
	if missingCli.Pattern.MatchString(message) {
		return &types.ProviderFailure{Kind: missingCli.Kind, Message: message}
	}
	return nil
}

// ClassifyProviderFailure returns the kind of the first pattern, in
// ProviderFailurePatterns order, that any message matches, with the first
// matching message. Only strings that are not blank count.
func ClassifyProviderFailure(messages ...any) *types.ProviderFailure {
	var candidates []string
	for _, value := range messages {
		if s, ok := value.(string); ok && jsstr.Trim(s) != "" {
			candidates = append(candidates, s)
		}
	}
	for _, p := range ProviderFailurePatterns {
		for _, message := range candidates {
			if p.Pattern.MatchString(message) {
				return &types.ProviderFailure{Kind: p.Kind, Message: message}
			}
		}
	}
	return nil
}

// FirstLine is the first line of the trimmed message; CRLF, LF and CR all
// end a line.
func FirstLine(message string) string {
	message = jsstr.Trim(message)
	if i := strings.IndexAny(message, "\r\n"); i >= 0 {
		return message[:i]
	}
	return message
}

// CodexProviderFailure diagnoses a codex run from its JSONL stdout and its
// stderr. A turn.completed event before any failure means there is none.
func CodexProviderFailure(stdout, stderr string) *types.ProviderFailure {
	var errs []string
	for _, line := range strings.Split(stdout, "\n") {
		parsed, ok := parseJSON(line)
		if !ok {
			// Only error events carry provider diagnostics. Agent messages can quote them.
			continue
		}
		event, ok := parsed.(map[string]any)
		if !ok {
			continue
		}
		eventType, _ := event["type"].(string)
		if eventType == "turn.completed" {
			return nil
		}
		if eventType == "error" || eventType == "turn.failed" {
			// event.error?.message ?? event.message ?? event.error
			var message any
			if inner, ok := event["error"].(map[string]any); ok {
				message = inner["message"]
			}
			if message == nil {
				message = event["message"]
			}
			if message == nil {
				message = event["error"]
			}
			if s, ok := message.(string); ok {
				errs = append(errs, s)
			}
		}
	}
	// Same order as ClassifyProviderFailure: pattern first, then JSONL events before stderr.
	for i, p := range ProviderFailurePatterns {
		for _, message := range errs {
			if p.Pattern.MatchString(message) {
				return &types.ProviderFailure{Kind: p.Kind, Message: message}
			}
		}
		// (?m): a line-anchored alternative (a bare `503 Service Unavailable`) matches on any stderr line.
		lines := multilinePatterns[i]
		if lines.MatchString(stderr) {
			return &types.ProviderFailure{Kind: p.Kind, Message: fromMatchingLine(stderr, lines)}
		}
	}
	return nil
}

// parseJSON is JSON.parse: one JSON value, surrounded only by whitespace.
// Numbers are kept as json.Number so that a value JSON.parse reads as
// Infinity does not fail the parse.
func parseJSON(text string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return value, true
}

// fromMatchingLine: stderr interleaves unrelated output (e.g.
// `Reconnecting...`) with the diagnostic. Start at the line where the
// pattern's match begins, even when the match wraps onto later lines, and
// keep the lines after it, which carry reset hints.
func fromMatchingLine(stderr string, pattern *regexp.Regexp) string {
	match := pattern.FindStringIndex(stderr)
	if match == nil {
		return stderr
	}
	// lastIndexOf(x, match.index) also looks at match.index itself: a match
	// can begin with the line break.
	start := strings.LastIndexAny(stderr[:match[0]+1], "\n\r") + 1
	return jsstr.Trim(stderr[start:])
}

var (
	// An ERROR log line, wherever its timestamp or colour codes leave the
	// level.
	errorLine = regexp.MustCompile(`\bERROR\b`)
	// A line logged by rmcp, the MCP client inside codex.
	rmcpLine = regexp.MustCompile(`\brmcp::`)
	// An ANSI colour code, which codex's tracing output carries on a terminal.
	ansiColour = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

// plainLine is a trimmed log line without its colour codes.
func plainLine(line string) string {
	return jsstr.Trim(ansiColour.ReplaceAllString(line, ""))
}

// CodexCause prefers codex's own error to an rmcp log line as the cause of a
// failed codex call (ADR 0317). When the failure's first line, the line a
// provider wait prints, is an rmcp line, the cause becomes the last ERROR
// line of stderr that is not from rmcp, without its colour codes, or,
// failing that, the exit status
// (`codex exited <code>`, "null" for a signal). The original message
// follows it on the next lines, so its reset hints still count. The kind is
// kept. Any other failure, and nil, is returned as it is.
func CodexCause(failure *types.ProviderFailure, stderr string, code *int) *types.ProviderFailure {
	if failure == nil || !rmcpLine.MatchString(plainLine(FirstLine(failure.Message))) {
		return failure
	}
	cause := ""
	lines := strings.FieldsFunc(stderr, func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		line := plainLine(lines[i])
		if errorLine.MatchString(line) && !rmcpLine.MatchString(line) {
			cause = line
			break
		}
	}
	if cause == "" {
		status := "null"
		if code != nil {
			status = strconv.Itoa(*code)
		}
		cause = "codex exited " + status
	}
	return &types.ProviderFailure{Kind: failure.Kind, Message: cause + "\n" + failure.Message}
}
