package audit

import (
	"bytes"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// taskKinds are the names a script, target or recipe must have, exactly, to
// be a candidate.
var taskKinds = map[string]Kind{
	"build":     KindBuild,
	"test":      KindTest,
	"lint":      KindLint,
	"typecheck": KindTypecheck,
	"e2e":       KindE2E,
}

const taskNames = `(build|test|lint|typecheck|e2e)`

// task is a target or recipe and its 1-based line.
type task struct {
	name string
	line int
}

type script struct {
	name, command string
	line          int
}

type packageJSON struct {
	workspaces bool
	scripts    []script
}

// parsePackageJSON reads the parts of a package.json that detection uses.
// Malformed JSON gives nothing at all, not the part before the mistake.
func parsePackageJSON(data []byte) packageJSON {
	var pkg packageJSON
	if !json.Valid(data) {
		return pkg
	}
	eachMember(data, func(key string, value []byte, _, valueStart int) {
		switch key {
		case "workspaces":
			pkg.workspaces = string(value) != "null"
		case "scripts":
			pkg.scripts = nil
			eachMember(value, func(name string, value []byte, keyEnd, _ int) {
				var command string
				if value[0] != '"' || json.Unmarshal(value, &command) != nil {
					return
				}
				line := 1 + bytes.Count(data[:valueStart+keyEnd], []byte("\n"))
				pkg.scripts = append(pkg.scripts, script{name, command, line})
			})
		}
	})
	return pkg
}

// eachMember calls visit for each member of a valid JSON object, with the
// offsets in object of the key's end and of the value's start. Any other
// value has no members.
func eachMember(object []byte, visit func(key string, value []byte, keyEnd, valueStart int)) {
	dec := json.NewDecoder(bytes.NewReader(object))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return
	}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return
		}
		keyEnd := int(dec.InputOffset())
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return
		}
		visit(key, value, keyEnd, int(dec.InputOffset())-len(value))
	}
}

func lines(data []byte) []string {
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}

var (
	makeTarget = regexp.MustCompile(`^` + taskNames + `[ \t]*:(.*)$`)
	// What follows the first colon when the line is no rule: the rest of
	// `:=`, `::=` or `:::=`, or a target-specific variable (`test: V = 1`).
	makeAssignment = regexp.MustCompile(`^(:{0,2}=|:?[ \t]*((export|override|private)[ \t]+)*[\w.-]+[ \t]*(:{0,3}|[+?!])=)`)
)

// makeTargets are the known targets of a Makefile, each at its first rule.
func makeTargets(data []byte) []task {
	var found []task
	for i, line := range lines(data) {
		m := makeTarget.FindStringSubmatch(line)
		if m != nil && !makeAssignment.MatchString(m[2]) {
			found = addTask(found, m[1], i+1)
		}
	}
	return found
}

func addTask(tasks []task, name string, line int) []task {
	if slices.ContainsFunc(tasks, func(t task) bool { return t.name == name }) {
		return tasks
	}
	return append(tasks, task{name, line})
}

var justRecipe = regexp.MustCompile(`^@?` + taskNames + `([ \t:].*)$`)

// justRecipes are the known recipes of a justfile that run without
// arguments.
func justRecipes(data []byte) []task {
	var found []task
	for i, line := range lines(data) {
		m := justRecipe.FindStringSubmatch(line)
		if m != nil && runsBare(m[2]) {
			found = addTask(found, m[1], i+1)
		}
	}
	return found
}

var justParameter = regexp.MustCompile(`^([*+]?)\$?[A-Za-z_][\w-]*[ \t]*(=?)`)

// runsBare reports whether header, the part of a line after a recipe's name,
// is a recipe header with no required parameter.
func runsBare(header string) bool {
	for {
		header = strings.TrimLeft(header, " \t")
		if strings.HasPrefix(header, ":") {
			return !strings.HasPrefix(header, ":=")
		}
		m := justParameter.FindStringSubmatch(header)
		if m == nil || (m[2] == "" && m[1] != "*") {
			return false
		}
		header = header[len(m[0]):]
		if m[2] != "" {
			n := justValueLen(strings.TrimLeft(header, " \t"))
			if n == 0 {
				return false
			}
			header = strings.TrimLeft(header, " \t")[n:]
		}
	}
}

// justValueLen is the length of the default value s starts with: a string, a
// backtick command, a parenthesized expression or a name. It is 0 when there
// is none that ends on this line.
func justValueLen(s string) int {
	depth := 0
	for i := 0; i < len(s); {
		switch c := s[i]; c {
		case '\'', '"', '`':
			quote := s[i : i+1]
			if triple := strings.Repeat(quote, 3); strings.HasPrefix(s[i:], triple) {
				quote = triple
			}
			i += len(quote)
			for !strings.HasPrefix(s[i:], quote) {
				if i < len(s) && s[i] == '\\' && c == '"' {
					i++
				}
				if i++; i >= len(s) {
					return 0
				}
			}
			i += len(quote)
		case '(':
			depth++
			i++
		case ')':
			depth--
			i++
		case ' ', '\t', ':':
			if depth <= 0 {
				return i
			}
			i++
		default:
			i++
		}
	}
	return 0
}

var plainPath = regexp.MustCompile(`^[\w./@+-]+$`)

// goWorkPackages are the package patterns of a go.work's use directories,
// sorted. A directory outside the repository is left out: the audit works in
// a checkout that does not have it.
func goWorkPackages(data []byte) []string {
	var found []string
	block := ""
	for _, line := range lines(data) {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		if block != "" {
			if line == ")" {
				block = ""
				continue
			}
			line = block + " " + line
		} else if verb, ok := strings.CutSuffix(line, "("); ok {
			block = strings.TrimSpace(verb)
			continue
		}
		dir, ok := strings.CutPrefix(line, "use")
		if !ok || dir == "" || !strings.ContainsAny(dir[:1], " \t\"`") {
			continue
		}
		dir = strings.TrimSpace(dir)
		if unquoted, err := strconv.Unquote(dir); err == nil {
			dir = unquoted
		}
		if dir == "" {
			continue
		}
		dir = path.Clean(dir)
		if path.IsAbs(dir) || dir == ".." || strings.HasPrefix(dir, "../") || strings.Contains(dir, ":") {
			continue
		}
		pattern := "./" + path.Join(dir, "...")
		if !plainPath.MatchString(pattern) {
			pattern = `"` + pattern + `"`
		}
		found = append(found, pattern)
	}
	slices.Sort(found)
	return slices.Compact(found)
}
