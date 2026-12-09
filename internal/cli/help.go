package cli

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// This file reproduces commander 12's Help class
// (node_modules/commander/lib/help.js) and suggestSimilar.js.

// helpWidth is the width help is wrapped to. commander uses the terminal's
// width and 80 when there is none; the Go port always uses 80 (ADR 0246).
const helpWidth = 80

// implicitHelpCommand is the `help [command]` commander adds to a command
// that has subcommands and no action.
func implicitHelpCommand() *command {
	return &command{
		name:        "help",
		description: "display help for command",
		arguments:   []*argument{{name: "command"}},
	}
}

func (c *command) visibleCommands() []*command {
	out := append([]*command{}, c.commands...)
	if c.hasHelpCommand() {
		out = append(out, implicitHelpCommand())
	}
	return out
}

// visibleOptions is the declared options plus -h, --help (no option here
// uses -h or --help, so the help option is never trimmed).
func (c *command) visibleOptions() []*option {
	return append(append([]*option{}, c.options...), helpOption)
}

func (c *command) visibleArguments() []*argument {
	for _, a := range c.arguments {
		if a.description != "" {
			return c.arguments
		}
	}
	return nil
}

// usage is .usage(): "[options] [command] <args>".
func (c *command) usage() string {
	// The help option is always on, so "[options]" always appears.
	parts := []string{"[options]"}
	if len(c.commands) > 0 {
		parts = append(parts, "[command]")
	}
	for _, a := range c.arguments {
		parts = append(parts, a.humanReadable())
	}
	return strings.Join(parts, " ")
}

func (c *command) commandUsage() string {
	ancestors := ""
	for p := c.parent; p != nil; p = p.parent {
		ancestors = p.name + " " + ancestors
	}
	return ancestors + c.name + " " + c.usage()
}

func (c *command) subcommandTerm() string {
	term := c.name
	if len(c.options) > 0 {
		term += " [options]"
	}
	var args []string
	for _, a := range c.arguments {
		args = append(args, a.humanReadable())
	}
	if len(args) > 0 {
		term += " " + strings.Join(args, " ")
	}
	return term
}

func (o *option) helpDescription() string {
	var extra []string
	if o.choices != nil {
		quoted := make([]string, len(o.choices))
		for i, ch := range o.choices {
			quoted[i] = jsstr.Encode(ch)
		}
		extra = append(extra, "choices: "+strings.Join(quoted, ", "))
	}
	// Every default here is a string, shown for an option that takes a value.
	if o.def != nil && (o.required || o.optional) {
		extra = append(extra, "default: "+jsstr.Encode(*o.def))
	}
	if len(extra) > 0 {
		return o.description + " (" + strings.Join(extra, ", ") + ")"
	}
	return o.description
}

// helpInformation is formatHelp at width 80.
func (c *command) helpInformation() string {
	termWidth := 0
	for _, o := range c.visibleOptions() {
		termWidth = max(termWidth, jsstr.Len(o.flags))
	}
	for _, sub := range c.visibleCommands() {
		termWidth = max(termWidth, jsstr.Len(sub.subcommandTerm()))
	}
	for _, a := range c.visibleArguments() {
		termWidth = max(termWidth, jsstr.Len(a.name))
	}
	const indent, separator = 2, 2
	formatItem := func(term, description string) string {
		if description == "" {
			return term
		}
		full := term + strings.Repeat(" ", max(0, termWidth+separator-jsstr.Len(term))) + description
		return wrap(full, helpWidth-indent, termWidth+separator)
	}
	formatList := func(items []string) string {
		lines := strings.Split(strings.Join(items, "\n"), "\n")
		for i := range lines {
			lines[i] = "  " + lines[i]
		}
		return strings.Join(lines, "\n")
	}

	output := []string{"Usage: " + c.commandUsage(), ""}
	if c.description != "" {
		output = append(output, wrap(c.description, helpWidth, 0), "")
	}
	var items []string
	for _, a := range c.visibleArguments() {
		items = append(items, formatItem(a.name, a.description))
	}
	if len(items) > 0 {
		output = append(output, "Arguments:", formatList(items), "")
	}
	items = nil
	for _, o := range c.visibleOptions() {
		items = append(items, formatItem(o.flags, o.helpDescription()))
	}
	if len(items) > 0 {
		output = append(output, "Options:", formatList(items), "")
	}
	items = nil
	for _, sub := range c.visibleCommands() {
		items = append(items, formatItem(sub.subcommandTerm(), sub.description))
	}
	if len(items) > 0 {
		output = append(output, "Commands:", formatList(items), "")
	}
	return strings.Join(output, "\n")
}

// jsSpace is JavaScript's \s; jsDot is JavaScript's . without the s flag.
const (
	jsSpace = `\t\n\x{0B}\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`
	jsDot   = `[^\n\r\x{2028}\x{2029}]`
)

var manualIndent = regexp.MustCompile(`[\n][ \f\t\x{0B}\x{A0}\x{1680}\x{2000}-\x{200A}\x{202F}\x{205F}\x{3000}\x{FEFF}]+`)

// wrap is Help.wrap with minColumnWidth 40. Go's regexp prefers the same
// match a backtracking engine does, so the pattern carries over; it counts
// code points where JavaScript counts UTF-16 units, which differs only for
// characters outside the BMP.
func wrap(str string, width, indent int) string {
	if manualIndent.MatchString(str) {
		return str
	}
	columnWidth := width - indent
	if columnWidth < 40 {
		return str
	}
	leading := jsstr.Slice(str, 0, indent)
	column := strings.Replace(jsstr.SliceFrom(str, indent), "\r\n", "\n", 1)
	indentString := strings.Repeat(" ", indent)
	breaks := jsSpace + `\x{200B}`
	re := regexp.MustCompile(`\n|` + jsDot + `{1,` + strconv.Itoa(columnWidth-1) + `}([` + breaks + `]|$)|[^` + breaks + `]+?([` + breaks + `]|$)`)
	lines := re.FindAllString(column, -1)
	for i, line := range lines {
		switch {
		case line == "\n":
			lines[i] = ""
		case i > 0:
			lines[i] = indentString + jsstr.TrimEnd(line)
		default:
			lines[i] = jsstr.TrimEnd(line)
		}
	}
	return leading + strings.Join(lines, "\n")
}

// editDistance is suggestSimilar.js's Damerau-Levenshtein distance over
// UTF-16 units, giving up past 3.
func editDistance(as, bs string) int {
	a, b := utf16.Encode([]rune(as)), utf16.Encode([]rune(bs))
	if abs(len(a)-len(b)) > 3 {
		return max(len(a), len(b))
	}
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := 0; j <= len(b); j++ {
		d[0][j] = j
	}
	for j := 1; j <= len(b); j++ {
		for i := 1; i <= len(a); i++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// suggestSimilar is "\n(Did you mean X?)" for the closest candidates, or "".
func suggestSimilar(word string, candidates []string) string {
	if len(candidates) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var unique []string
	for _, c := range candidates {
		if !seen[c] {
			seen[c] = true
			unique = append(unique, c)
		}
	}
	searchingOptions := strings.HasPrefix(word, "--")
	if searchingOptions {
		word = word[2:]
		for i, c := range unique {
			unique[i] = c[2:]
		}
	}
	var similar []string
	best := 3
	for _, candidate := range unique {
		if jsstr.Len(candidate) <= 1 {
			continue
		}
		distance := editDistance(word, candidate)
		length := max(jsstr.Len(word), jsstr.Len(candidate))
		if float64(length-distance)/float64(length) > 0.4 {
			if distance < best {
				best = distance
				similar = []string{candidate}
			} else if distance == best {
				similar = append(similar, candidate)
			}
		}
	}
	// localeCompare; every name here is lower-case ASCII.
	sort.Strings(similar)
	if searchingOptions {
		for i, s := range similar {
			similar[i] = "--" + s
		}
	}
	switch {
	case len(similar) > 1:
		return "\n(Did you mean one of " + strings.Join(similar, ", ") + "?)"
	case len(similar) == 1:
		return "\n(Did you mean " + similar[0] + "?)"
	}
	return ""
}
